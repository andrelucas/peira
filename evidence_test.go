package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	batchclient "k8s.io/client-go/kubernetes/typed/batch/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
)

type archiveEntry struct {
	name string
	data []byte
	kind byte
}

func makeArchive(t *testing.T, entries ...archiveEntry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "evidence.tar")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	writer := tar.NewWriter(file)
	for _, entry := range entries {
		if err := writer.WriteHeader(&tar.Header{Name: entry.name, Size: int64(len(entry.data)), Mode: 0600, Typeflag: entry.kind}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLargeEvidenceReports(t *testing.T) {
	const size = 260
	var junit strings.Builder
	fmt.Fprintf(&junit, `<testsuite tests="%d">`, size)
	var cases []testCase
	for i := range size {
		name := fmt.Sprintf("TestLarge/subtest-%03d", i+1)
		fmt.Fprintf(&junit, `<testcase name="%s" time="0.01"/>`, name)
		duration := int64(10)
		cases = append(cases, testCase{Name: name, Status: "passed", Duration: &duration})
	}
	junit.WriteString("</testsuite>")
	ct, err := json.Marshal(ctrfReport{ReportFormat: "CTRF", SpecVersion: "0.3.0", Results: reportResults{
		Tool: reportTool{Name: "test"}, Summary: summarize(cases), Tests: cases,
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []struct {
		format string
		data   []byte
	}{{"junit", []byte(junit.String())}, {"ctrf", ct}} {
		t.Run(sample.format, func(t *testing.T) {
			if len(sample.data) <= reportLimit {
				t.Fatal("sample fits in a Pod termination message")
			}
			path := makeArchive(t,
				archiveEntry{name: "./events.jsonl", data: []byte("test events\n")},
				archiveEntry{name: "./report" + reportExtension(sample.format), data: sample.data},
				archiveEntry{name: "./diagnostics/detail.txt", data: []byte("test diagnostics\n")},
			)
			data, err := archiveReport(path, sample.format)
			if err != nil || !bytes.Equal(sample.data, data) {
				t.Fatalf("retrieve report: %v", err)
			}
			cases, err := parseCases(sample.format, string(data))
			if err != nil || len(cases) != size || summarize(cases).Passed != size || cases[size-1].Name != "TestLarge/subtest-260" {
				t.Fatalf("import report: %d cases, %v", len(cases), err)
			}
		})
	}
}

func TestEvidenceReportSelection(t *testing.T) {
	for _, entries := range [][]archiveEntry{
		{{name: "../report.xml", data: []byte("wrong file")}},
		{{name: "report.xml", kind: tar.TypeSymlink}},
		{{name: "report.xml", data: []byte("one")}, {name: "./report.xml", data: []byte("two")}},
	} {
		if _, err := archiveReport(makeArchive(t, entries...), "junit"); err == nil {
			t.Fatalf("accepted invalid report entries: %+v", entries)
		}
	}
	var data bytes.Buffer
	writer := &archiveWriter{Writer: &data, remaining: 3}
	if n, err := writer.Write([]byte("four")); n != 3 || err == nil || writer.writeError() == nil || data.String() != "fou" {
		t.Fatalf("oversized archive write: %d, %q, %v", n, data.String(), err)
	}
}

func TestEvidenceJobCompletionPhases(t *testing.T) {
	const collectionWindow = time.Second
	const report = `<testsuite tests="1"><testcase name="TestProbe" time="0.1"/></testsuite>`
	archive, err := os.ReadFile(makeArchive(t, archiveEntry{name: "report.xml", data: []byte(report)}))
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		name              string
		archiveDelay      time.Duration
		conditionDelay    time.Duration
		executionExpired  bool
		logFails          bool
		neverComplete     bool
		failedJob         bool
		exitCode          int32
		wantError         string
		wantDeadlineError bool
	}{
		{name: "late Job completion", archiveDelay: 650 * time.Millisecond, conditionDelay: 500 * time.Millisecond},
		{name: "completion deadline", neverComplete: true, wantError: "Kubernetes Job completion: wait for terminal Job state:", wantDeadlineError: true},
		{name: "execution deadline", executionExpired: true, wantError: "test execution:", wantDeadlineError: true},
		{name: "log failure", logFails: true, wantError: "evidence collection: collect logs:"},
		{name: "failed Job after zero exit", failedJob: true, wantError: "Kubernetes Job completion: Job failed"},
		{name: "nonzero container exit", exitCode: 7, failedJob: true, wantError: "test execution: test container exited 7"},
	} {
		t.Run(check.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				job := batch.Job{ObjectMeta: meta.ObjectMeta{Name: "test", UID: "job-uid"}}
				controller := true
				worker := core.ContainerState{Terminated: &core.ContainerStateTerminated{ExitCode: check.exitCode}}
				if check.executionExpired {
					worker = core.ContainerState{Running: &core.ContainerStateRunning{}}
				}
				pod := core.Pod{
					ObjectMeta: meta.ObjectMeta{Name: "worker", UID: "pod-uid", OwnerReferences: []meta.OwnerReference{{UID: job.UID, Controller: &controller}}},
					Status: core.PodStatus{Phase: core.PodRunning, ContainerStatuses: []core.ContainerStatus{
						{Name: "test", State: worker},
						{Name: evidenceContainer, State: core.ContainerState{Running: &core.ContainerStateRunning{}}},
					}},
				}
				var released time.Time
				client := &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
					if err := r.Context().Err(); err != nil {
						return nil, err
					}
					w := httptest.NewRecorder()
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case "/api/v1/namespaces/probe/pods":
						_ = json.NewEncoder(w).Encode(core.PodList{Items: []core.Pod{pod}})
					case "/api/v1/namespaces/probe/pods/worker":
						_ = json.NewEncoder(w).Encode(pod)
					case "/api/v1/namespaces/probe/pods/worker/log":
						if check.logFails {
							http.Error(w, "log access denied", http.StatusForbidden)
							break
						}
						w.Header().Set("Content-Type", "text/plain")
						_, _ = io.WriteString(w, "worker log\n")
					case "/apis/batch/v1/namespaces/probe/jobs/test":
						current := job
						if !released.IsZero() && !check.neverComplete && time.Since(released) >= check.conditionDelay {
							condition := batch.JobCondition{Type: batch.JobComplete, Status: core.ConditionTrue}
							if check.failedJob {
								condition.Type, condition.Reason = batch.JobFailed, "BackoffLimitExceeded"
							}
							current.Status.Conditions = []batch.JobCondition{condition}
						}
						_ = json.NewEncoder(w).Encode(current)
					default:
						t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
						http.NotFound(w, r)
					}
					return w.Result(), nil
				})}
				config := &rest.Config{Host: "http://peira.test", ContentConfig: rest.ContentConfig{ContentType: "application/json"}}
				coreAPI, err := coreclient.NewForConfigAndClient(config, client)
				if err != nil {
					t.Fatal(err)
				}
				batchAPI, err := batchclient.NewForConfigAndClient(config, client)
				if err != nil {
					t.Fatal(err)
				}
				api := cluster{core: coreAPI, batch: batchAPI}
				execute := func(ctx context.Context, _, _ string, stdout io.Writer, command ...string) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					switch command[0] {
					case "tar":
						time.Sleep(check.archiveDelay)
						if err := ctx.Err(); err != nil {
							return err
						}
						_, err := stdout.Write(archive)
						return err
					case "touch":
						released = time.Now()
						return nil
					default:
						return fmt.Errorf("unexpected exec command %q", command[0])
					}
				}
				ctx := t.Context()
				if check.executionExpired {
					expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
					defer stop()
					ctx = expired
				}
				completionWindow := time.Second
				if check.neverComplete {
					completionWindow = 150 * time.Millisecond
				}
				output := t.TempDir()
				result := api.collectEvidenceJobWithWindows(ctx, "probe", &job, testConfig{Report: "junit", Evidence: true}, output, collectionWindow, completionWindow, execute)
				if check.wantError == "" {
					if result.err != nil || result.condition == nil || result.condition.Type != batch.JobComplete {
						t.Fatalf("expected Job completion, got %v, %v", result.condition, result.err)
					}
				} else if result.err == nil || !strings.Contains(result.err.Error(), check.wantError) ||
					errors.Is(result.err, context.DeadlineExceeded) != check.wantDeadlineError {
					t.Fatalf("expected %q, got %v", check.wantError, result.err)
				}
				if check.neverComplete && (result.condition != nil || strings.Contains(result.err.Error(), "test execution")) {
					t.Fatalf("completion deadline reported as an execution failure: %v, %v", result.condition, result.err)
				}
				if !check.executionExpired && (result.exitCode == nil || *result.exitCode != check.exitCode) {
					t.Fatalf("worker exit status = %v, want %d", result.exitCode, check.exitCode)
				}
				if len(result.cases) != 1 || result.cases[0].Name != "TestProbe" || result.cases[0].Status != "passed" {
					t.Fatalf("lost the reported outcome: %+v", result.cases)
				}
				artifacts := map[string][]byte{"evidence.tar": archive, "test.xml": []byte(report)}
				if !check.logFails {
					artifacts["test.log"] = []byte("worker log\n")
				}
				for name, want := range artifacts {
					if data, err := os.ReadFile(filepath.Join(output, name)); err != nil || !bytes.Equal(want, data) {
						t.Fatalf("lost %s: %v", name, err)
					}
				}
			})
		})
	}
}
