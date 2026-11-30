//go:build linux

package bridge

import (
	"context"
	"encoding/json"
	"io"
	"syscall"
	"testing"
	"time"

	"github.com/Microsoft/hcsshim/internal/bridgeutils/gcserr"
	"github.com/Microsoft/hcsshim/internal/guest/prot"
	"github.com/Microsoft/hcsshim/internal/guest/runtime/hcsv2"
	"github.com/Microsoft/hcsshim/internal/guest/stdio"
	"github.com/Microsoft/hcsshim/pkg/securitypolicy"
)

func signalRequest(t *testing.T, cid string, pid uint32, signal int) *Request {
	t.Helper()
	message, err := json.Marshal(map[string]interface{}{
		"ContainerId": cid, "ProcessId": pid, "Options": map[string]int{"Signal": signal},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &Request{Context: context.Background(), Message: message, ContainerID: cid}
}

func TestSignalExternalProcess(t *testing.T) {
	for _, signal := range []int{0, int(syscall.SIGTERM)} {
		t.Run(syscall.Signal(signal).String(), func(t *testing.T) {
			host := hcsv2.NewHost(nil, nil, &securitypolicy.OpenDoorSecurityPolicyEnforcer{}, io.Discard)
			b := &Bridge{hostState: host}
			pid, err := host.ExecProcess(context.Background(), hcsv2.UVMContainerID,
				prot.ProcessParameters{CommandArgs: []string{"/bin/sleep", "60"}, WorkingDirectory: "/"}, stdio.ConnectionSettings{})
			if err != nil {
				t.Fatal(err)
			}
			p, err := host.GetExternalProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
			exit, done := p.Wait()
			defer close(done)
			defer p.Kill(context.Background(), syscall.SIGKILL)
			// A container request must retain container lookup/policy semantics, even
			// when the PID happens to identify an external process.
			_, err = b.signalProcessV2(signalRequest(t, "missing-container", uint32(pid), 0))
			if err == nil {
				t.Fatal("container lookup was bypassed")
			}
			select {
			case <-exit:
				t.Fatal("container request killed external process")
			default:
			}
			if _, err := b.signalProcessV2(signalRequest(t, hcsv2.UVMContainerID, uint32(pid), signal)); err != nil {
				t.Fatal(err)
			}
			select {
			case code := <-exit:
				if code == 0 {
					t.Fatal("signal returned a successful exit")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("external process did not exit")
			}
			_, err = b.signalProcessV2(signalRequest(t, hcsv2.UVMContainerID, uint32(pid), 0))
			if hr, _ := gcserr.GetHresult(err); hr != gcserr.HrErrNotFound {
				t.Fatalf("exited process: %v", err)
			}
		})
	}
}

func TestSignalUnknownExternalProcess(t *testing.T) {
	b := &Bridge{hostState: hcsv2.NewHost(nil, nil, nil, io.Discard)}
	_, err := b.signalProcessV2(signalRequest(t, hcsv2.UVMContainerID, 0, 0))
	if hr, _ := gcserr.GetHresult(err); hr != gcserr.HrErrNotFound {
		t.Fatalf("unknown process: %v", err)
	}
	if !capabilities.GuestDefinedCapabilities.ExternalProcessSignalSupported {
		t.Fatal("missing external signal capability")
	}
}
