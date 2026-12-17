//go:build linux

package hcsv2

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"reflect"
	"syscall"
	"testing"
	"time"

	oci "github.com/opencontainers/runtime-spec/specs-go"

	"github.com/Microsoft/hcsshim/pkg/securitypolicy"
)

type signalPolicyEnforcer struct {
	securitypolicy.OpenDoorSecurityPolicyEnforcer
	err         error
	calls       int
	containerID string
	signal      syscall.Signal
	init        bool
	args        []string
}

func (p *signalPolicyEnforcer) EnforceSignalContainerProcessPolicy(_ context.Context, id string, signal syscall.Signal, init bool, args []string) error {
	p.calls++
	p.containerID, p.signal, p.init, p.args = id, signal, init, args
	return p.err
}

func TestSignalContainerProcessPolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		init bool
		deny bool
	}{
		{"init allowed", true, false},
		{"exec allowed", false, false},
		{"init denied", true, true},
		{"exec denied", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("/bin/sleep", "60")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			t.Cleanup(func() {
				_ = cmd.Process.Kill()
				select {
				case <-exited:
				case <-time.After(5 * time.Second):
					t.Error("process cleanup timed out")
				}
			})
			denied := errors.New("signal denied by policy")
			policy := &signalPolicyEnforcer{}
			if tc.deny {
				policy.err = denied
			}
			host := NewHost(nil, nil, policy, io.Discard)
			container := &Container{id: "signal-container", processes: make(map[uint32]*containerProcess)}
			container.setStatus(containerRunning)
			process := &containerProcess{c: container, pid: uint32(cmd.Process.Pid), init: tc.init, spec: &oci.Process{Args: cmd.Args}}
			if tc.init {
				container.initProcess = process
			} else {
				container.initProcess = &containerProcess{pid: 0}
				container.processes[process.pid] = process
			}
			if err := host.AddContainer(container.id, container); err != nil {
				t.Fatal(err)
			}
			err := host.SignalContainerProcess(context.Background(), container.id, process.pid, syscall.SIGTERM)
			if policy.calls != 1 || policy.containerID != container.id || policy.signal != syscall.SIGTERM || policy.init != tc.init || !reflect.DeepEqual(policy.args, cmd.Args) {
				t.Fatalf("unexpected policy invocation: %+v", policy)
			}
			if tc.deny {
				if !errors.Is(err, denied) {
					t.Fatalf("policy error not preserved: %v", err)
				}
				if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
					t.Fatalf("denied process is not alive: %v", err)
				}
				select {
				case err := <-exited:
					exited <- err
					t.Fatalf("denied signal terminated process: %v", err)
				default:
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-exited:
				exited <- err
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatalf("expected signal exit: %v", err)
				}
				status := exit.Sys().(syscall.WaitStatus)
				if !status.Signaled() || status.Signal() != syscall.SIGTERM {
					t.Fatalf("wrong exit: %v", status)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("allowed signal did not terminate process")
			}
		})
	}
}
