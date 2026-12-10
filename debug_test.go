package main

import (
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	core "k8s.io/api/core/v1"
)

func TestDebugProfileSelection(t *testing.T) {
	test := testConfig{Name: "debug", Debuggers: map[string]debugProfile{
		"lldb":  {Command: []string{"lldb-server"}},
		"delve": {AttachCommand: []string{"dlv", "attach", "{pid}"}},
	}}
	for _, check := range []struct {
		profile, job, message string
		attach                bool
	}{
		{message: "--debugger"},
		{profile: "lldb", job: "worker", message: "case driver"},
		{profile: "delve", message: "no launch command"},
		{profile: "lldb", attach: true, message: "no attachCommand"},
	} {
		if _, _, err := test.debugger(check.profile, check.job, false, check.attach); err == nil || !strings.Contains(err.Error(), check.message) {
			t.Errorf("profile %q job %q: got %v, want %q", check.profile, check.job, err, check.message)
		}
	}
	delete(test.Debuggers, "lldb")
	if name, _, err := test.debugger("", "", false, true); name != "delve" || err != nil {
		t.Fatalf("single profile: name %q, error %v", name, err)
	}
}

func TestLiveDebugPreservesWorkerCommand(t *testing.T) {
	job, test, err := prepareCaseJob("case", "debug", caseJobRequest{Manifest: []byte(runtimeManifest)})
	if err != nil {
		t.Fatal(err)
	}
	worker := &job.Spec.Template.Spec.Containers[0]
	worker.Command, worker.Args = []string{"python", "parent.py"}, []string{"input"}
	worker.SecurityContext = &core.SecurityContext{
		Capabilities: &core.Capabilities{Drop: []core.Capability{"ALL"}},
	}
	debug := debugSession{attach: true, profile: debugProfile{Command: []string{"unused"}, Ptrace: true}, startup: time.Minute, duration: 5 * time.Minute}
	debug.apply(&job, test)
	if !slices.Equal(worker.Command, []string{"python", "parent.py"}) || !slices.Equal(worker.Args, []string{"input"}) || len(worker.Env) != 1 {
		t.Fatalf("live attach rewrote the workload launch: %+v", worker)
	}
	caps := worker.SecurityContext.Capabilities
	if !slices.Equal(caps.Drop, []core.Capability{"ALL"}) || !slices.Equal(caps.Add, []core.Capability{"SYS_PTRACE"}) || *job.Spec.ActiveDeadlineSeconds <= 300 {
		t.Fatalf("unexpected debug capability or deadline: %+v, %d", caps, *job.Spec.ActiveDeadlineSeconds)
	}
}

func TestAttachSelectorAndReadyMarker(t *testing.T) {
	for _, selector := range []attachSelector{{}, {Process: "relative"}, {Process: "/test", PID: 5}, {PID: -5}} {
		if selector.validate() == nil {
			t.Errorf("invalid selector was accepted: %+v", selector)
		}
	}
	for _, selector := range []attachSelector{{Process: "/test"}, {PID: 5}} {
		if err := selector.validate(); err != nil {
			t.Error(err)
		}
	}
	log, err := os.CreateTemp(t.TempDir(), "debugger")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	output := &debuggerOutput{file: log, marker: []byte("listening"), ready: make(chan struct{})}
	if _, err := io.WriteString(output, "server lis"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-output.ready:
		t.Fatal("partial log marker signalled readiness")
	default:
	}
	if _, err := io.WriteString(output, "tening\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-output.ready:
	default:
		t.Fatal("split log marker did not signal readiness")
	}
}
