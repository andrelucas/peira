package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestExclusiveAdmission(t *testing.T) {
	for _, scenario := range []struct {
		name, failedTest, cleanupError, cancelAt string
		failFast                                 bool
		want                                     []string
	}{
		{name: "drain and resume", want: []string{"pass", "pass", "pass", "pass", "pass"}},
		{name: "resume after assertion failure", failedTest: "solo", want: []string{"pass", "pass", "fail", "pass", "pass"}},
		{name: "fail-fast during drain", failedTest: "first", failFast: true, want: []string{"fail", "pass", "not_run", "not_run", "not_run"}},
		{name: "fail-fast during exclusive workload", failedTest: "solo", failFast: true, want: []string{"pass", "pass", "fail", "not_run", "not_run"}},
		{name: "cancel during drain", cancelAt: "second", want: []string{"pass", "pass", "blocked", "blocked", "blocked"}},
		{name: "cancel during exclusive cleanup", cancelAt: "solo", want: []string{"pass", "pass", "pass", "blocked", "blocked"}},
		{name: "cleanup fails during drain", cleanupError: "second", want: []string{"pass", "pass", "blocked", "blocked", "blocked"}},
		{name: "exclusive cleanup fails", cleanupError: "solo", want: []string{"pass", "pass", "pass", "blocked", "blocked"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			writeConfig(t, root, `concurrency: 2
tests:
- {name: last-a, image: image, command: [test], report: junit}
- {name: second, priority: 2, image: image, command: [test], report: junit}
- {name: solo, priority: 1, exclusive: true, image: image, command: [test], report: junit}
- {name: first, priority: 3, image: image, command: [test], report: junit}
- {name: last-b, image: image, command: [test], report: junit}
`)
			cfg, err := loadConfig(root)
			if err != nil {
				t.Fatal(err)
			}
			tests, err := selectTests(cfg, "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			cfg.observed = make(map[string]int64)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			jobStarts := make(chan string, len(tests))
			deletions := make(chan string, len(tests))
			before, after := make(chan struct{}), make(chan struct{})
			// A successful DELETE leaves the namespace present until verification is released.
			verify := map[string]chan struct{}{"second": make(chan struct{}), "solo": make(chan struct{})}
			namespaces := map[string]core.Namespace{}
			deleting := map[string]bool{}
			var admitted []string
			var mu sync.Mutex
			client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
				if req.Body != nil {
					defer req.Body.Close()
				}
				parts := strings.Split(strings.TrimPrefix(req.URL.Path, "/"), "/")
				recorder := httptest.NewRecorder()
				recorder.Header().Set("Content-Type", "application/json")
				write := func(object any) { _ = json.NewEncoder(recorder).Encode(object) }
				if len(parts) == 3 && req.Method == http.MethodPost {
					var ns core.Namespace
					if err := json.NewDecoder(req.Body).Decode(&ns); err != nil {
						return nil, err
					}
					name := ns.Annotations["peira.dev/test"]
					mu.Lock()
					for _, active := range namespaces {
						if name == "solo" || active.Annotations["peira.dev/test"] == "solo" {
							t.Errorf("%s admitted before cleanup of %s was verified", name, active.Annotations["peira.dev/test"])
						}
					}
					admitted = append(admitted, name)
					ns.UID = types.UID(ns.Name + "-uid")
					namespaces[ns.Name] = ns
					mu.Unlock()
					write(ns)
					return recorder.Result(), nil
				}
				nsName := parts[3]
				if parts[0] == "apis" {
					nsName = parts[4]
				}
				mu.Lock()
				ns, isDeleting := namespaces[nsName], deleting[nsName]
				mu.Unlock()
				name := ns.Annotations["peira.dev/test"]
				job := batch.Job{ObjectMeta: meta.ObjectMeta{Name: "test", UID: types.UID(nsName + "-job")}}
				switch {
				case len(parts) == 4 && req.Method == http.MethodDelete:
					mu.Lock()
					deleting[nsName] = true
					mu.Unlock()
					deletions <- name
					write(meta.Status{Status: "Success"})
				case len(parts) == 4 && isDeleting:
					if gate := verify[name]; gate != nil {
						select {
						case <-gate:
						case <-t.Context().Done():
							return nil, t.Context().Err()
						}
					}
					if name == scenario.cancelAt {
						cancel()
					}
					if name == scenario.cleanupError {
						recorder.WriteHeader(http.StatusForbidden)
						write(meta.Status{TypeMeta: meta.TypeMeta{APIVersion: "v1", Kind: "Status"},
							Status: "Failure", Reason: meta.StatusReasonForbidden, Message: "cannot verify cleanup", Code: 403})
						break
					}
					mu.Lock()
					delete(namespaces, nsName)
					mu.Unlock()
					recorder.WriteHeader(http.StatusNotFound)
					write(meta.Status{Status: "Failure", Reason: meta.StatusReasonNotFound, Code: 404})
				case len(parts) == 4:
					write(ns)
				case len(parts) == 6 && parts[5] == "jobs" && req.Method == http.MethodPost:
					jobStarts <- name
					write(job)
				case len(parts) == 7 && parts[5] == "jobs":
					var release <-chan struct{}
					if name != "solo" {
						release = before
						if strings.HasPrefix(name, "last-") {
							release = after
						}
						select {
						case <-release:
						case <-req.Context().Done():
							return nil, req.Context().Err()
						}
					}
					job.Status.Conditions = []batch.JobCondition{{Type: batch.JobComplete, Status: core.ConditionTrue}}
					write(job)
				case len(parts) == 5 && parts[4] == "pods":
					message := `<testsuite><testcase name="probe"/></testsuite>`
					if name == scenario.failedTest {
						message = `<testsuite><testcase name="probe"><failure message="probe failed"/></testcase></testsuite>`
					}
					controller := true
					write(core.PodList{Items: []core.Pod{{
						ObjectMeta: meta.ObjectMeta{Name: "test-pod", OwnerReferences: []meta.OwnerReference{{UID: job.UID, Controller: &controller}}},
						Status: core.PodStatus{ContainerStatuses: []core.ContainerStatus{{Name: "test", State: core.ContainerState{
							Terminated: &core.ContainerStateTerminated{Message: message},
						}}}},
					}}})
				case len(parts) == 7 && parts[6] == "log":
					recorder.Header().Set("Content-Type", "text/plain")
					_, _ = io.WriteString(recorder, "test log\n")
				default:
					return nil, fmt.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				}
				return recorder.Result(), nil
			})}
			apiConfig := &rest.Config{Host: "http://peira.test", QPS: -1, ContentConfig: rest.ContentConfig{ContentType: "application/json"}}
			coreAPI, err := coreclient.NewForConfigAndClient(apiConfig, client)
			if err != nil {
				t.Fatal(err)
			}
			batchAPI, err := batchclient.NewForConfigAndClient(apiConfig, client)
			if err != nil {
				t.Fatal(err)
			}
			api := cluster{core: coreAPI, batch: batchAPI, context: "fake"}
			dir := t.TempDir()
			complete := make(chan ctrfReport, 1)
			go func() { complete <- api.run(ctx, cfg, tests, dir, io.Discard, scenario.failFast) }()
			deadline := time.After(8 * time.Second)
			next := func(events <-chan string) string {
				t.Helper()
				select {
				case name := <-events:
					return name
				case report := <-complete:
					t.Fatalf("run ended before expected event: %+v", report.Results)
				case <-deadline:
					t.Fatal("timed out waiting for run event")
				}
				return ""
			}
			checkPair := func(events <-chan string, a, b string) {
				t.Helper()
				pair := []string{next(events), next(events)}
				if !slices.Contains(pair, a) || !slices.Contains(pair, b) {
					t.Fatalf("events: got %v, want %s and %s", pair, a, b)
				}
			}
			verifyCleanup := func(name string) {
				t.Helper()
				select {
				case started := <-jobStarts:
					t.Fatalf("%s started while %s was awaiting verified cleanup", started, name)
				case <-time.After(30 * time.Millisecond):
					close(verify[name])
				}
			}
			checkPair(jobStarts, "first", "second")
			close(before)
			checkPair(deletions, "first", "second")
			verifyCleanup("second")
			if scenario.want[2] == "pass" || scenario.want[2] == "fail" {
				if name := next(jobStarts); name != "solo" {
					t.Fatalf("exclusive Job must run next, got %s", name)
				}
				if name := next(deletions); name != "solo" {
					t.Fatalf("expected exclusive cleanup, got %s", name)
				}
				verifyCleanup("solo")
			}
			if scenario.want[3] == "pass" {
				checkPair(jobStarts, "last-a", "last-b")
			}
			close(after)
			select {
			case report := <-complete:
				workloads := report.Results.Extra["workloads"].([]workloadResult)
				order := []string{"first", "second", "solo", "last-a", "last-b"}
				if len(workloads) != len(order) {
					t.Fatalf("report did not include the full selection: %+v", workloads)
				}
				var statuses, expectedAdmission []string
				for i, workload := range workloads {
					statuses = append(statuses, workload.Status)
					if workload.Name == "solo" || workload.Name == "second" {
						want := workload.Finished - workload.Admitted
						if workload.Name == scenario.cleanupError || workload.Name == scenario.cancelAt {
							want = 0
						}
						if got := cfg.observed[workload.Name]; got != want {
							t.Errorf("duration of %s = %d ms, want %d", workload.Name, got, want)
						}
					}
					if workload.Name != order[i] || workload.Exclusive != (workload.Name == "solo") {
						t.Errorf("incorrect selection at position %d (want %s): %+v", i, order[i], workload)
					}
					if scenario.want[i] == "pass" || scenario.want[i] == "fail" {
						expectedAdmission = append(expectedAdmission, workload.Name)
					}
				}
				if !slices.Equal(statuses, scenario.want) || !slices.Equal(admitted, expectedAdmission) {
					t.Fatalf("outcomes %v (want %v), admitted %v (want %v)", statuses, scenario.want, admitted, expectedAdmission)
				}
				if scenario.cleanupError != "" && !slices.ContainsFunc(report.Results.Errors, func(err reportError) bool {
					stage, _ := err.Extra["stage"].(string)
					return strings.HasPrefix(stage, "cleanup ") && strings.Contains(err.Message, "cannot verify cleanup")
				}) {
					t.Fatalf("missing cleanup error: %+v", report.Results.Errors)
				}
			case <-deadline:
				t.Fatal("run did not finish")
			}
		})
	}
}
