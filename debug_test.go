package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	batchclient "k8s.io/client-go/kubernetes/typed/batch/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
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

func TestJobFinishesBeforeDebuggerIsReady(t *testing.T) {
	client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/api/v1/namespaces/test/pods":
			_, _ = io.WriteString(w, `{"items":[]}`)
		case "/apis/batch/v1/namespaces/test/jobs/worker":
			_, _ = io.WriteString(w, `{"metadata":{"uid":"job-uid"},"status":{"conditions":[{"type":"Complete","status":"True"}]}}`)
		default:
			t.Errorf("unexpected request %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
		return w.Result(), nil
	})}
	cfg := &rest.Config{Host: "http://peira.test"}
	coreAPI, err := coreclient.NewForConfigAndClient(cfg, client)
	if err != nil {
		t.Fatal(err)
	}
	batchAPI, err := batchclient.NewForConfigAndClient(cfg, client)
	if err != nil {
		t.Fatal(err)
	}
	c := cluster{core: coreAPI, batch: batchAPI}
	job := &batch.Job{ObjectMeta: meta.ObjectMeta{Name: "worker", UID: "job-uid"}}
	test := testConfig{debug: &debugSession{attach: true}}
	if err := c.serveDebugger(t.Context(), "test", job, test, t.TempDir()); err != nil {
		t.Fatalf("optional attach failed: %v", err)
	}
	test.debug.attach = false
	test.debug.profile.ReadyLog = "listening"
	if err := c.serveDebugger(t.Context(), "test", job, test, t.TempDir()); !errors.Is(err, errJobFinishedBeforeDebugReady) {
		t.Fatalf("start-paused Job finished without a ready debugger: %v", err)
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
