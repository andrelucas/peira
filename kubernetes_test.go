package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	batchclient "k8s.io/client-go/kubernetes/typed/batch/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
)

type testTransport func(*http.Request) (*http.Response, error)

func (transport testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

type testOutput func(string)

func (output testOutput) Write(p []byte) (int, error) {
	output(string(p))
	return len(p), nil
}

func TestNamespaceTestLabel(t *testing.T) {
	for _, check := range []struct{ name, label string }{
		{"Smoke.Read_2", "Smoke.Read_2"},
		{"/smoke/check health/", "smoke-check-health"},
		{strings.Repeat("a", 62) + "/worker", strings.Repeat("a", 62)},
		{"δοκιμή", "test"},
	} {
		if got := testNameLabel(check.name); got != check.label {
			t.Errorf("testNameLabel(%q) = %q, want %q", check.name, got, check.label)
		}
	}
}

func TestGatedFixtureAdmission(t *testing.T) {
	t.Run("terminal reports", func(t *testing.T) { testGatedFixtureAdmission(t, false, false) })
	t.Run("live failure continues by default", func(t *testing.T) { testGatedFixtureAdmission(t, true, false) })
	t.Run("live failure stops admission", func(t *testing.T) { testGatedFixtureAdmission(t, true, true) })
}

func testGatedFixtureAdmission(t *testing.T, live, failFast bool) {
	const failedLeaf = "TestCopy/restart"
	cfg, err := loadConfig(".")
	if err != nil {
		t.Fatal(err)
	}
	tests, err := selectTests(cfg, "parallel", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range tests {
		tests[i].selection = &testSelection{Roots: []string{"TestCopy"}, BinarySHA256: artifactHash}
	}
	if live {
		root := t.TempDir()
		writePodFile(t, root, "worker.yaml", examplePod)
		for i := range tests {
			if tests[i].Name == "parallel/high-priority" {
				tests[i].Events = "test2json"
				tests[i].Pod = "worker.yaml"
				tests[i].Container = "worker"
				tests[i].Image, tests[i].Command = "", nil
				if err := tests[i].loadPod(root); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "kapp"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	byName := make(map[string]testConfig)
	for _, test := range tests {
		byName[test.Name] = test
	}
	type admission struct{ namespace, test string }
	started := make(chan admission, 4)
	var mu sync.Mutex
	namespaces := map[string]core.Namespace{}
	jobs := map[string]batch.Job{}
	selected := map[string]string{}
	released := map[string]bool{}
	maxActive := 0
	emitLive := make(chan struct{})
	client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("follow") == "true" {
			if container := req.URL.Query().Get("container"); container != "worker" {
				t.Errorf("live log container = %q, want worker", container)
			}
			select {
			case <-emitLive:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			recorder := httptest.NewRecorder()
			recorder.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(recorder, `ordinary container output
{"Action":"output","Package":"other","Test":"TestCopy/restart","Output":"unrelated assertion\n"}
{"Action":"output","Package":"example/copy","Test":"TestCopy/restart","Output":"expected 409, got 503\n"}
{"Action":"fail","Package":"example/copy","Test":"TestCopy/restart","Elapsed":0.1}
`)
			return recorder.Result(), nil
		}
		mu.Lock()
		defer mu.Unlock()
		if req.Body != nil {
			defer req.Body.Close()
		}
		recorder := httptest.NewRecorder()
		recorder.Header().Set("Content-Type", "application/json")
		write := func(object any) {
			if err := json.NewEncoder(recorder).Encode(object); err != nil {
				t.Error(err)
			}
		}
		notFound := func() {
			recorder.WriteHeader(http.StatusNotFound)
			write(meta.Status{Status: "Failure", Reason: meta.StatusReasonNotFound, Code: 404})
		}
		parts := strings.Split(strings.TrimPrefix(req.URL.Path, "/"), "/")
		switch {
		case len(parts) == 3 && parts[2] == "namespaces" && req.Method == http.MethodPost:
			var ns core.Namespace
			if err := json.NewDecoder(req.Body).Decode(&ns); err != nil {
				t.Error(err)
			}
			ns.UID = types.UID(ns.Name + "-uid")
			namespaces[ns.Name] = ns
			maxActive = max(maxActive, len(namespaces))
			if len(namespaces) > 2 {
				t.Error("admitted more than two fixture namespaces")
			}
			write(ns)
		case len(parts) == 4 && parts[2] == "namespaces":
			ns, exists := namespaces[parts[3]]
			if !exists {
				notFound()
				break
			}
			if req.Method == http.MethodDelete {
				var options meta.DeleteOptions
				if err := json.NewDecoder(req.Body).Decode(&options); err != nil || options.Preconditions == nil || options.Preconditions.UID == nil || *options.Preconditions.UID != ns.UID {
					t.Errorf("namespace cleanup lacks UID precondition: %v", err)
				}
				delete(namespaces, ns.Name)
				write(meta.Status{Status: "Success"})
			} else {
				write(ns)
			}
		case len(parts) == 6 && parts[5] == "jobs" && req.Method == http.MethodPost:
			ns := parts[4]
			var job batch.Job
			if err := json.NewDecoder(req.Body).Decode(&job); err != nil {
				t.Error(err)
			}
			job.UID = types.UID(ns + "-job")
			jobs[ns] = job
			for _, container := range job.Spec.Template.Spec.Containers {
				for _, env := range container.Env {
					if env.Name == "PEIRA_TEST_ID" {
						if got := namespaces[ns].Annotations["peira.dev/test"]; got != env.Value {
							t.Errorf("namespace %s test annotation = %q, want %q", ns, got, env.Value)
						}
						if got, want := namespaces[ns].Labels["peira.dev/test"], strings.ReplaceAll(env.Value, "/", "-"); got != want {
							t.Errorf("namespace %s test label = %q, want %q", ns, got, want)
						}
						selected[ns] = env.Value
						started <- admission{ns, env.Value}
					}
				}
			}
			write(job)
		case len(parts) == 7 && parts[5] == "jobs":
			job := jobs[parts[4]]
			if released[parts[4]] {
				job.Status.Conditions = []batch.JobCondition{{Type: batch.JobComplete, Status: core.ConditionTrue}}
			}
			write(job)
		case len(parts) == 5 && parts[4] == "pods":
			ns := parts[3]
			job := jobs[ns]
			test := byName[selected[ns]]
			controller := true
			var message string
			if test.Report == "junit" {
				message = `<testsuite tests="1"><testcase name="probe" time="0.1"/></testsuite>`
			} else {
				message = `{"reportFormat":"CTRF","specVersion":"0.3.0","results":{"tool":{"name":"selftest"},"summary":{"tests":1,"passed":1},"tests":[{"name":"probe","status":"passed","duration":100}]}}`
			}
			write(core.PodList{Items: []core.Pod{{
				ObjectMeta: meta.ObjectMeta{Name: "test-pod", UID: types.UID(ns + "-pod"), OwnerReferences: []meta.OwnerReference{{UID: job.UID, Controller: &controller}}},
				Status: core.PodStatus{ContainerStatuses: []core.ContainerStatus{{Name: test.testContainer(), ImageID: "docker-pullable://test@" + workerDigest, State: core.ContainerState{
					Terminated: &core.ContainerStateTerminated{Message: message},
				}}}},
			}}})
		case len(parts) == 7 && parts[4] == "pods" && parts[6] == "log":
			if container, want := req.URL.Query().Get("container"), byName[selected[parts[3]]].testContainer(); container != want {
				t.Errorf("terminal log container = %q, want %q", container, want)
			}
			recorder.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(recorder, "fixture test log\n")
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			notFound()
		}
		return recorder.Result(), nil
	})}
	config := &rest.Config{Host: "http://peira.test", ContentConfig: rest.ContentConfig{
		ContentType: "application/json", AcceptContentTypes: "application/json",
	}}
	coreAPI, err := coreclient.NewForConfigAndClient(config, client)
	if err != nil {
		t.Fatal(err)
	}
	batchAPI, err := batchclient.NewForConfigAndClient(config, client)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	api := cluster{core: coreAPI, batch: batchAPI, context: "fake"}
	complete := make(chan ctrfReport, 1)
	diagnostic := make(chan string, 1)
	notRun := make(chan string, len(tests))
	output := t.TempDir()
	go func() {
		complete <- api.run(ctx, cfg, tests, output, testOutput(func(line string) {
			if strings.HasPrefix(line, "LIVE FAIL") {
				diagnostic <- line
			}
			if strings.HasPrefix(line, "NOT RUN") {
				notRun <- line
			}
		}), failFast)
	}()
	next := func() admission {
		t.Helper()
		select {
		case event := <-started:
			return event
		case <-ctx.Done():
			t.Fatal("fixture test did not reach the Job gate")
			return admission{}
		}
	}
	release := func(ns string) {
		mu.Lock()
		defer mu.Unlock()
		released[ns] = true
	}
	first, second := next(), next()
	names := []string{first.test, second.test}
	if !slices.Contains(names, "parallel/high-priority") || !slices.Contains(names, "parallel/one") || first.namespace == second.namespace {
		t.Fatalf("first wave: %+v, %+v", first, second)
	}
	if live {
		close(emitLive)
		select {
		case line := <-diagnostic:
			if !strings.Contains(line, "example/copy "+failedLeaf) || !strings.Contains(line, "expected 409, got 503") || !strings.Contains(line, "pod=test-pod") || strings.Contains(line, "unrelated assertion") {
				t.Fatalf("unexpected live diagnostic: %s", line)
			}
		case <-ctx.Done():
			t.Fatal("live diagnostic did not arrive while both Jobs were still gated")
		}
		if first.test == "parallel/high-priority" {
			first, second = second, first
		}
	}
	release(first.namespace)
	if failFast {
		for _, name := range []string{"parallel/two", "parallel/three"} {
			select {
			case line := <-notRun:
				if !strings.Contains(line, name) {
					t.Fatalf("expected %s to be left unrun, got %s", name, line)
				}
			case other := <-started:
				t.Fatalf("admitted %s while the failing Job was still running", other.test)
			case <-ctx.Done():
				t.Fatal("queued work was not accounted for while the failing Job was still running")
			}
		}
		release(second.namespace)
	} else {
		third := next()
		if third.test != "parallel/two" {
			t.Fatalf("third admission: %+v", third)
		}
		mu.Lock()
		_, secondStillActive := namespaces[second.namespace]
		mu.Unlock()
		if !secondStillActive {
			t.Fatal("teardown of the first namespace removed the second")
		}
		format := byName[first.test].Report
		files, err := filepath.Glob(filepath.Join(output, "test-*", "test"+reportExtension(format)))
		if err != nil || len(files) != 1 {
			t.Fatalf("expected one raw test report with another Job gated, got %v, %v", files, err)
		}
		data, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		if cases, err := parseCases(format, string(data)); err != nil || len(cases) != 1 {
			t.Fatalf("expected one case in the retained raw report, got %v, %v", cases, err)
		}
		release(second.namespace)
		fourth := next()
		if fourth.test != "parallel/three" {
			t.Fatalf("fourth admission: %+v", fourth)
		}
		release(third.namespace)
		release(fourth.namespace)
	}
	select {
	case report := <-complete:
		wantPassed, wantErrors := 4, 0
		workloads := report.Results.Extra["workloads"].([]workloadResult)
		first := workloads[0]
		if first.PodUID == "" || first.JobUID == "" || first.ImageDigest != workerDigest || first.ArtifactDir != "test-1" {
			t.Fatalf("missing workload identity: %+v", first)
		}
		if report.RunID == "" || first.Admitted < report.Results.Summary.Start || first.Collected < first.Admitted ||
			first.Finished < first.Collected || first.Finished > report.Results.Summary.Stop {
			t.Fatalf("missing run ID or invalid collection interval: run %q, workload %+v", report.RunID, first)
		}
		if live {
			wantErrors = 1
			failure := workloads[0].FirstFailure
			if failure == nil || failure.Test != failedLeaf || failure.Output != "expected 409, got 503\n" || failure.JobUID == "" || failure.PodUID == "" {
				t.Fatalf("missing retained failure: %+v", failure)
			}
			if failFast {
				wantPassed = 2
				for _, item := range workloads[2:] {
					if item.Status != "not_run" || item.Reason != "fail-fast" || item.Namespace != "" || item.ArtifactDir != "" ||
						item.Selection == nil || !slices.Equal(item.Selection.Roots, []string{"TestCopy"}) || item.Selection.BinarySHA256 != artifactHash {
						t.Fatalf("unexpected queued workload: %+v", item)
					}
				}
			}
		}
		if report.Results.Summary.Passed != wantPassed || len(report.Results.Errors) != wantErrors {
			t.Fatalf("run report: %+v", report.Results)
		}
		if maxActive != 2 || len(namespaces) != 0 {
			t.Fatalf("namespace admission or cleanup mismatch: max %d, left %v", maxActive, namespaces)
		}
	case <-ctx.Done():
		t.Fatal("run did not finish after releasing all four tests")
	}
}
