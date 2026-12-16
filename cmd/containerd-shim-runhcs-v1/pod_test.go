//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"strconv"
	"sync"
	"testing"

	"github.com/Microsoft/hcsshim/pkg/annotations"
	task "github.com/containerd/containerd/api/runtime/task/v2"
	"github.com/containerd/errdefs"
	specs "github.com/opencontainers/runtime-spec/specs-go"
)

var _ = (shimPod)(&testShimPod{})

type testShimPod struct {
	id string

	tasks sync.Map
}

func (tsp *testShimPod) ID() string {
	return tsp.id
}

func (tsp *testShimPod) CreateTask(ctx context.Context, req *task.CreateTaskRequest, s *specs.Spec) (shimTask, error) {
	return nil, errdefs.ErrNotImplemented
}

func (tsp *testShimPod) GetTask(tid string) (shimTask, error) {
	v, loaded := tsp.tasks.Load(tid)
	if loaded {
		return v.(shimTask), nil
	}
	return nil, errdefs.ErrNotFound
}

func (tsp *testShimPod) ListTasks() (_ []shimTask, err error) {
	var tasks []shimTask
	tsp.tasks.Range(func(key, value interface{}) bool {
		wt, ok := value.(shimTask)
		if !ok {
			err = fmt.Errorf("failed to load tasks %s", key)
			return false
		}
		tasks = append(tasks, wt)
		return true
	})
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

func (tsp *testShimPod) KillTask(ctx context.Context, tid, eid string, signal uint32, all bool) error {
	s, err := tsp.GetTask(tid)
	if err != nil {
		return err
	}
	return s.KillExec(ctx, eid, signal, all)
}

func (tsp *testShimPod) DeleteTask(ctx context.Context, tid string) error {
	t, err := tsp.GetTask(tid)
	if err != nil {
		return err
	}

	e, err := t.GetExec("")
	if err != nil {
		return err
	}
	switch e.State() {
	case shimExecStateRunning:
		return errdefs.ErrFailedPrecondition
	default:
	}

	if tid != tsp.ID() {
		tsp.tasks.Delete(tid)
	}
	return nil
}

// Pod tests

func TestWcowSandboxTaskReason(t *testing.T) {
	for _, testCase := range []struct {
		name        string
		isWCOW      bool
		hasParent   bool
		annotation  map[string]string
		unsupported bool
		wantReason  string
		wantCheck   bool
		wantError   bool
	}{
		{name: "no runtime opt-in", isWCOW: true},
		{name: "explicit legacy", isWCOW: true, annotation: map[string]string{annotations.WCOWReadyOnCreate: "false"}},
		{name: "ready", isWCOW: true, annotation: map[string]string{annotations.WCOWReadyOnCreate: "true"}, wantReason: "ready-on-create", wantCheck: true},
		{name: "unsupported", isWCOW: true, annotation: map[string]string{annotations.WCOWReadyOnCreate: "true"}, unsupported: true, wantCheck: true, wantError: true},
		{name: "malformed", isWCOW: true, annotation: map[string]string{annotations.WCOWReadyOnCreate: ""}, wantError: true},
		{name: "Hyper-V unchanged", isWCOW: true, hasParent: true, annotation: map[string]string{annotations.WCOWReadyOnCreate: "false"}, wantReason: "hypervisor-isolation"},
		{name: "LCOW unchanged", hasParent: true, annotation: map[string]string{annotations.WCOWReadyOnCreate: "true"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			checked := false
			reason, err := wcowSandboxTaskReason(testCase.isWCOW, testCase.hasParent, testCase.annotation, func() error {
				checked = true
				if testCase.unsupported {
					return errors.New("unsupported HNS version")
				}
				return nil
			})
			if reason != testCase.wantReason || checked != testCase.wantCheck || (err != nil) != testCase.wantError {
				t.Fatalf("reason=%q, capability checked=%t, error=%v; want reason=%q, checked=%t, error=%t", reason, checked, err, testCase.wantReason, testCase.wantCheck, testCase.wantError)
			}
		})
	}
}

func setupTestPodWithFakes(t *testing.T) (*pod, *testShimTask) {
	t.Helper()
	st := &testShimTask{
		id:    t.Name(),
		exec:  newTestShimExec(t.Name(), t.Name(), 10),
		execs: make(map[string]*testShimExec),
	}
	// Add a 2nd exec
	seid := strconv.Itoa(rand.Int())
	st.execs[seid] = newTestShimExec(t.Name(), seid, int(rand.Int31()))
	p := &pod{
		id:          t.Name(),
		sandboxTask: st,
	}
	return p, st
}

func setupTestTaskInPod(t *testing.T, p *pod) *testShimTask {
	t.Helper()
	tid := strconv.Itoa(rand.Int())
	wt := &testShimTask{
		id:   tid,
		exec: newTestShimExec(tid, tid, int(rand.Int31())),
	}
	p.workloadTasks.Store(wt.id, wt)
	return wt
}

func Test_pod_ID(t *testing.T) {
	p := pod{id: t.Name()}
	id := p.ID()
	if id != t.Name() {
		t.Fatalf("pod should of returned ID: %s, got: %s", t.Name(), id)
	}
}

func Test_pod_GetTask_SandboxID(t *testing.T) {
	p, st := setupTestPodWithFakes(t)
	t1, err := p.GetTask(t.Name())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
	if t1 != st {
		t.Fatal("should have returned sandbox task")
	}
}

func Test_pod_GetTask_WorkloadID_NotCreated_Error(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	t1, err := p.GetTask("thisshouldnotmatch")

	verifyExpectedError(t, t1, err, errdefs.ErrNotFound)
}

func Test_pod_GetTask_WorkloadID_Created_Success(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	t2 := setupTestTaskInPod(t, p)

	resp, err := p.GetTask(t2.ID())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
	if resp != t2 {
		t.Fatal("should have returned workload task")
	}
}

// kill tests

func Test_pod_KillTask_UnknownTaskID_Error(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	err := p.KillTask(context.TODO(), "thisshouldnotmatch", "", 0xf, false)

	verifyExpectedError(t, nil, err, errdefs.ErrNotFound)
}

func Test_pod_KillTask_SandboxID_UnknownExecID_Error(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	err := p.KillTask(context.TODO(), t.Name(), "thisshouldnotmatch", 0xf, false)

	verifyExpectedError(t, nil, err, errdefs.ErrNotFound)
}

func Test_pod_KillTask_SandboxID_InitExecID_Success(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	err := p.KillTask(context.TODO(), t.Name(), "", 0xf, false)
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
}

func Test_pod_KillTask_SandboxID_InitExecID_All_Success(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	// Add two workload tasks
	setupTestTaskInPod(t, p)
	setupTestTaskInPod(t, p)
	err := p.KillTask(context.TODO(), t.Name(), "", 0xf, true)
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
}

func Test_pod_KillTask_SandboxID_2ndExecID_Success(t *testing.T) {
	p, t1 := setupTestPodWithFakes(t)
	for k := range t1.execs {
		err := p.KillTask(context.TODO(), t.Name(), k, 0xf, false)
		if err != nil {
			t.Fatalf("should not have failed, got: %v", err)
		}
	}
}

func Test_pod_KillTask_SandboxID_2ndExecID_All_Error(t *testing.T) {
	p, t1 := setupTestPodWithFakes(t)
	for k := range t1.execs {
		err := p.KillTask(context.TODO(), t.Name(), k, 0xf, true)

		verifyExpectedError(t, nil, err, errdefs.ErrFailedPrecondition)
	}
}

func Test_pod_KillTask_WorkloadID_InitExecID_Success(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	t1 := setupTestTaskInPod(t, p)

	err := p.KillTask(context.TODO(), t1.ID(), "", 0xf, false)
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
}

func Test_pod_KillTask_WorkloadID_InitExecID_All_Success(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	t1 := setupTestTaskInPod(t, p)

	err := p.KillTask(context.TODO(), t1.ID(), "", 0xf, true)
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
}

func Test_pod_KillTask_WorkloadID_2ndExecID_Success(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	t1 := setupTestTaskInPod(t, p)

	for k := range t1.execs {
		err := p.KillTask(context.TODO(), t1.ID(), k, 0xf, false)
		if err != nil {
			t.Fatalf("should not have failed, got: %v", err)
		}
	}
}

func Test_pod_KillTask_WorkloadID_2ndExecID_All_Error(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	t1 := setupTestTaskInPod(t, p)

	for k := range t1.execs {
		err := p.KillTask(context.TODO(), t1.ID(), k, 0xf, true)

		verifyExpectedError(t, nil, err, errdefs.ErrFailedPrecondition)
	}
}

// delete tests

func Test_pod_DeleteTask_SandboxID(t *testing.T) {
	p, st := setupTestPodWithFakes(t)

	err := p.KillTask(context.Background(), st.ID(), "", 0xf, true)
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	err = p.DeleteTask(context.Background(), st.ID())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	// it should not be possible to delete the sandbox task
	_, err = p.GetTask(t.Name())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
}

func Test_pod_DeleteTask_SandboxID_Running(t *testing.T) {
	p, st := setupTestPodWithFakes(t)

	// start the task
	e, err := st.GetExec("")
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
	err = e.Start(context.Background())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	err = p.DeleteTask(context.Background(), st.ID())
	verifyExpectedError(t, nil, err, errdefs.ErrFailedPrecondition)
}

func Test_pod_DeleteTask_SandboxID_Repeated(t *testing.T) {
	p, st := setupTestPodWithFakes(t)

	err := p.KillTask(context.Background(), st.ID(), "", 0xf, true)
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	err = p.DeleteTask(context.Background(), st.ID())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	err = p.DeleteTask(context.Background(), st.ID())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
}

func Test_pod_DeleteTask_TaskID(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	st := setupTestTaskInPod(t, p)

	err := p.KillTask(context.Background(), st.ID(), "", 0xf, true)
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	err = p.DeleteTask(context.Background(), st.ID())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	_, err = p.GetTask(st.ID())
	verifyExpectedError(t, nil, err, errdefs.ErrNotFound)
}

func Test_pod_DeleteTask_TaskID_Running(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	st := setupTestTaskInPod(t, p)

	// start the task
	e, err := st.GetExec("")
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}
	err = e.Start(context.Background())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	err = p.DeleteTask(context.Background(), st.ID())
	verifyExpectedError(t, nil, err, errdefs.ErrFailedPrecondition)

	// should not actually delete the sandbox task
	_, err = p.GetTask(t.Name())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	stp, err := p.GetTask(st.ID())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	if stp != st {
		t.Fatalf("task should not have changed: %v != %v", st, stp)
	}
}

func Test_pod_DeleteTask_TaskID_Repeated(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	st := setupTestTaskInPod(t, p)

	err := p.KillTask(context.Background(), st.ID(), "", 0xf, true)
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	err = p.DeleteTask(context.Background(), st.ID())
	if err != nil {
		t.Fatalf("should not have failed, got: %v", err)
	}

	err = p.DeleteTask(context.Background(), st.ID())
	verifyExpectedError(t, nil, err, errdefs.ErrNotFound)
}

func Test_pod_DeleteTask_TaskID_Not_Created(t *testing.T) {
	p, _ := setupTestPodWithFakes(t)
	// Add two workload tasks
	setupTestTaskInPod(t, p)
	setupTestTaskInPod(t, p)

	err := p.KillTask(context.Background(), strconv.Itoa(rand.Int()), "", 0xf, true)
	verifyExpectedError(t, nil, err, errdefs.ErrNotFound)
}

func getWCOWSpecsWithAnnotations(annotation map[string]string, isIsolated bool, processUser string) *specs.Spec {
	spec := &specs.Spec{
		Windows:     &specs.Windows{},
		Annotations: annotation,
		Process: &specs.Process{
			User: specs.User{Username: processUser},
		},
	}

	if isIsolated {
		spec.Windows.HyperV = &specs.WindowsHyperV{}
	}
	return spec
}

func Test_pod_UpdateConfigForHostProcessContainer(t *testing.T) {
	testCases := []struct {
		testName              string
		podSpec               *specs.Spec
		containerSpec         *specs.Spec
		expectedContainerSpec *specs.Spec
		expectedError         string
	}{
		{
			testName: "privileged container in unprivileged pod (isolated hpc)",
			podSpec:  getWCOWSpecsWithAnnotations(map[string]string{}, true, ""),
			containerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, true, ""),
			expectedContainerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, true, ""),
			expectedError: "",
		},
		{
			testName: "privileged container in privileged pod (isolated hpc)",
			podSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, true, ""),
			containerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, true, ""),
			expectedContainerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, true, ""),
			expectedError: "",
		},
		{
			testName: "normal container in privileged pod (process hpc)",
			podSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, false, ""),
			containerSpec:         getWCOWSpecsWithAnnotations(map[string]string{}, false, ""),
			expectedContainerSpec: nil,
			expectedError:         "cannot create a normal process isolated container if the pod sandbox is a job container running on host",
		},
		{
			testName: "normal container in privileged pod (isolated hpc)",
			podSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, true, ""),
			containerSpec:         getWCOWSpecsWithAnnotations(map[string]string{}, false, ""),
			expectedContainerSpec: getWCOWSpecsWithAnnotations(map[string]string{}, false, ""),
			expectedError:         "",
		},
		{
			testName: "annotations passthrough (isolated hpc)",
			podSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer:      "true",
				annotations.HostProcessInheritUser:    "true",
				annotations.HostProcessRootfsLocation: "C:\\test",
			}, true, ""),
			containerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, true, ""),
			expectedContainerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer:      "true",
				annotations.HostProcessInheritUser:    "true",
				annotations.HostProcessRootfsLocation: "C:\\test",
			}, true, ""),
			expectedError: "",
		},
		{
			testName: "annotations passthrough (process hpc)",
			podSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer:      "true",
				annotations.HostProcessInheritUser:    "true",
				annotations.HostProcessRootfsLocation: "C:\\test",
			}, false, ""),
			containerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, false, ""),
			expectedContainerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer:      "true",
				annotations.HostProcessInheritUser:    "true",
				annotations.HostProcessRootfsLocation: "C:\\test",
			}, false, ""),
			expectedError: "",
		},
		{
			testName: "no annotation passthrough for normal containers (isolated hpc)",
			podSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessInheritUser:    "true",
				annotations.HostProcessRootfsLocation: "C:\\test",
			}, true, ""),
			containerSpec:         getWCOWSpecsWithAnnotations(map[string]string{}, true, ""),
			expectedContainerSpec: getWCOWSpecsWithAnnotations(map[string]string{}, true, ""),
			expectedError:         "",
		},
		{
			testName: "no changes in user process for normal containers (isolated hpc)",
			podSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer:   "true",
				annotations.HostProcessInheritUser: "true",
			}, true, ""),
			containerSpec:         getWCOWSpecsWithAnnotations(map[string]string{}, true, ""),
			expectedContainerSpec: getWCOWSpecsWithAnnotations(map[string]string{}, true, ""),
			expectedError:         "",
		},
		{
			testName: "set inherit user annotation to false for normal containers (isolated hpc)",
			podSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessContainer: "true",
			}, true, ""),
			containerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessInheritUser: "true",
			}, true, ""),
			expectedContainerSpec: getWCOWSpecsWithAnnotations(map[string]string{
				annotations.HostProcessInheritUser: "false",
			}, true, ""),
			expectedError: "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.testName, func(t *testing.T) {
			p := &pod{spec: tc.podSpec}

			err := p.updateConfigForHostProcessContainer(tc.containerSpec)
			if err == nil && tc.expectedError != "" {
				t.Fatalf("should have failed with '%s'", tc.expectedError)
			}
			if err != nil && err.Error() != tc.expectedError {
				t.Fatalf("should have failed with '%s', actual: '%s'", tc.expectedError, err.Error())
			}

			if tc.expectedContainerSpec != nil {
				equal := reflect.DeepEqual(tc.containerSpec, tc.expectedContainerSpec)
				if !equal {
					t.Fatalf("containerSpec expected: %+v, got: %+v", tc.expectedContainerSpec, tc.containerSpec)
				}
			}
		})
	}
}
