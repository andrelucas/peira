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

func TestGatedFixtureAdmission(t *testing.T) {
	cfg, err := loadConfig(".")
	if err != nil {
		t.Fatal(err)
	}
	tests, err := selectTests(cfg, "parallel", "", "")
	if err != nil {
		t.Fatal(err)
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
	client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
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
			for _, env := range job.Spec.Template.Spec.Containers[0].Env {
				if env.Name == "PEIRA_TEST_ID" {
					selected[ns] = env.Value
					started <- admission{ns, env.Value}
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
			controller := true
			var message string
			if byName[selected[ns]].Report == "junit" {
				message = `<testsuite tests="1"><testcase name="probe" time="0.1"/></testsuite>`
			} else {
				message = `{"reportFormat":"CTRF","specVersion":"0.3.0","results":{"tool":{"name":"selftest"},"summary":{"tests":1,"passed":1},"tests":[{"name":"probe","status":"passed","duration":100}]}}`
			}
			write(core.PodList{Items: []core.Pod{{
				ObjectMeta: meta.ObjectMeta{Name: "test-pod", OwnerReferences: []meta.OwnerReference{{UID: job.UID, Controller: &controller}}},
				Status: core.PodStatus{ContainerStatuses: []core.ContainerStatus{{Name: "test", State: core.ContainerState{
					Terminated: &core.ContainerStateTerminated{Message: message},
				}}}},
			}}})
		case len(parts) == 7 && parts[4] == "pods" && parts[6] == "log":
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
	output := t.TempDir()
	go func() { complete <- api.run(ctx, cfg, tests, output, io.Discard) }()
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
	release(first.namespace)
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
	release(second.namespace)
	fourth := next()
	if fourth.test != "parallel/three" {
		t.Fatalf("fourth admission: %+v", fourth)
	}
	release(third.namespace)
	release(fourth.namespace)
	select {
	case report := <-complete:
		if report.Results.Summary.Passed != 4 || len(report.Results.Errors) != 0 {
			t.Fatalf("run report: %+v", report.Results)
		}
		if maxActive != 2 || len(namespaces) != 0 {
			t.Fatalf("namespace admission or cleanup mismatch: max %d, left %v", maxActive, namespaces)
		}
	case <-ctx.Done():
		t.Fatal("run did not finish after releasing all four tests")
	}
}
