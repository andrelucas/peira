package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func interruptedReport(t *testing.T) (string, config, ctrfReport) {
	t.Helper()
	dir := t.TempDir()
	cfg := config{root: dir, DefaultGroup: "unrelated", Concurrency: 1, Timeout: time.Minute}
	var workloads []workloadResult
	var cases []testCase
	for i, status := range []string{"pass", "fail", "error", "blocked"} {
		test := testConfig{Name: status, Image: "worker:v1", Command: []string{"test"}, Report: "junit"}
		var err error
		test.templateHash, err = test.templateFingerprint()
		if err != nil {
			t.Fatal(err)
		}
		cfg.Tests = append(cfg.Tests, test)
		w := workloadResult{Name: status, Format: "junit", TemplateSHA256: test.templateHash, Status: status}
		if i < 3 {
			w.Admitted, w.Collected, w.Finished = 10, 20, 30
			w.ArtifactDir = fmt.Sprintf("test-%d", i+1)
			w.Namespace = fmt.Sprintf("peira-old-%d", i+1)
			w.JobUID = "original-job"
			if err := os.Mkdir(filepath.Join(dir, w.ArtifactDir), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, w.ArtifactDir, "test.log"), []byte(status), 0600); err != nil {
				t.Fatal(err)
			}
			outcome := "passed"
			if status == "fail" {
				outcome = "failed"
			}
			cases = append(cases, testCase{Name: "assert", Suite: []string{status}, Status: outcome, TestID: status, Duration: new(int64)})
		}
		if i >= 2 {
			w.Reason = "cancelled"
		}
		workloads = append(workloads, w)
	}
	cfg.Tests = append(cfg.Tests, testConfig{Name: "other"})
	report := ctrfReport{ReportFormat: "CTRF", SpecVersion: "0.3.0", RunID: "old", Results: reportResults{
		Tool: reportTool{Name: "peira"}, Tests: cases, Summary: summarize(cases),
		Errors: []reportError{{Message: "context canceled", Extra: map[string]any{"workload": "error"}}, {Message: "context canceled", Extra: map[string]any{"stage": "execution"}}},
		Extra:  map[string]any{"workloads": workloads, "kubeContext": "local", "cancelled": true},
	}}
	path := filepath.Join(dir, "report.json")
	if err := writeJSON(path, report); err != nil {
		t.Fatal(err)
	}
	return path, cfg, report
}

func TestResumeSelection(t *testing.T) {
	path, cfg, report := interruptedReport(t)
	for _, legacy := range []bool{false, true} {
		if legacy {
			delete(report.Results.Extra, "cancelled")
			report.Results.Errors[1].Message = "interrupt signal received"
			workloads := report.Results.Extra["workloads"].([]workloadResult)
			for i := range workloads {
				workloads[i].Reason = ""
			}
			if err := writeJSON(path, report); err != nil {
				t.Fatal(err)
			}
		}
		p, err := readResume(path, false)
		if err != nil {
			t.Fatal(err)
		}
		tests, err := p.selection(cfg)
		if err != nil || len(tests) != 4 {
			t.Fatalf("selection: %v, %d tests", err, len(tests))
		}
		pending, err := p.pending(tests)
		if err != nil || len(pending) != 2 || pending[0].Name != "error" || pending[1].Name != "blocked" || len(p.kept) != 2 {
			t.Fatalf("pending %v, retained %d: %v", pending, len(p.kept), err)
		}
	}
}

func TestResumeIncompatible(t *testing.T) {
	path, cfg, _ := interruptedReport(t)
	for _, change := range []func(*testConfig){
		func(t *testConfig) { t.templateHash = "different" },
		func(t *testConfig) { t.fixtureHash = "different" },
		func(t *testConfig) {
			t.selection = &testSelection{Roots: []string{"TestNew"}, BinarySHA256: artifactHash}
		},
		func(t *testConfig) { t.Exclusive = true },
	} {
		p, err := readResume(path, false)
		if err != nil {
			t.Fatal(err)
		}
		tests, err := p.selection(cfg)
		if err != nil {
			t.Fatal(err)
		}
		change(&tests[0])
		if _, err = p.pending(tests); err == nil || !strings.Contains(err.Error(), "pass") {
			t.Fatalf("mismatch: %v", err)
		}
	}
	p, err := readResume(path, false)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Tests = cfg.Tests[1:]
	if _, err := p.selection(cfg); err == nil {
		t.Fatal("accepted missing workload")
	}
}

func TestResumeDriverInputs(t *testing.T) {
	dir := t.TempDir()
	test := testConfig{Driver: []string{"./driver", "--inputs", "settings.json"}, Renderer: []string{"./driver", "render"}}
	writePodFile(t, dir, "driver", "driver v1")
	writePodFile(t, dir, "settings.json", "original")
	before, err := test.driverFingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	writePodFile(t, dir, "settings.json", "changed")
	if after, err := test.driverFingerprint(dir); err != nil || before == after {
		t.Fatalf("driver input change undetected: %v", err)
	}
}

func TestResumeLiveFailure(t *testing.T) {
	path, cfg, report := interruptedReport(t)
	report.Results.Extra["workloads"].([]workloadResult)[2].FirstFailure = &liveFailure{Test: "TestFailedBeforeCancellation"}
	if err := writeJSON(path, report); err != nil {
		t.Fatal(err)
	}
	p, err := readResume(path, false)
	if err != nil {
		t.Fatal(err)
	}
	tests, err := p.selection(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := p.pending(tests)
	if err != nil || len(pending) != 2 || len(p.Results.Errors) != 1 || !strings.Contains(p.Results.Errors[0].Message, "TestFailedBeforeCancellation") {
		t.Fatalf("lost the failure before interruption: %v %+v", err, p.Results.Errors)
	}
}

func TestResumeRepeated(t *testing.T) {
	path, cfg, _ := interruptedReport(t)
	for i := range 2 {
		p, err := readResume(path, false)
		if err != nil {
			t.Fatal(err)
		}
		tests, err := p.selection(cfg)
		if err != nil {
			t.Fatal(err)
		}
		pending, err := p.pending(tests)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := p.carryEvidence(dir, len(pending)); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		next := (cluster{context: "local"}).run(ctx, cfg, pending, dir, io.Discard, true)
		p.merge(&next)
		w := next.Results.Extra["workloads"].([]workloadResult)
		if next.RunID == p.RunID || next.Results.Extra["resumedFrom"] != p.RunID || len(w) != 4 ||
			next.Results.Summary.Passed != 1 || next.Results.Summary.Failed != 1 || len(next.Results.Tests) != 2 {
			t.Fatalf("attempt %d: %+v", i, next)
		}
		for _, saved := range w[2:] {
			data, err := os.ReadFile(filepath.Join(dir, saved.ArtifactDir, "test.log"))
			if err != nil || string(data) != saved.Name || saved.OriginRunID != "old" || saved.JobUID != "original-job" {
				t.Fatalf("bad retained outcome %+v: %s %v", saved, data, err)
			}
		}
		path = filepath.Join(dir, "report.json")
		if err := writeJSON(path, next); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResumeOptions(t *testing.T) {
	if err := runCLI(t.Context(), []string{"run", "--resume="}, t.TempDir(), io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "report.json") {
		t.Fatalf("empty resume path: %v", err)
	}
	for _, flag := range []string{"--group", "--label", "--filter", "--workload", "--root", "--replay"} {
		err := runCLI(t.Context(), []string{"run", "--resume", "prior.json", flag, "something"}, t.TempDir(), io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "--resume") {
			t.Fatalf("accepted %s: %v", flag, err)
		}
	}
}

func TestRetryOptions(t *testing.T) {
	path, _, _ := interruptedReport(t)
	root := t.TempDir()
	writeConfig(t, root, `tests:
- {name: fail, image: worker:v2, command: [test], report: junit}
`)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--retry-failed"}, "report.json"},
		{[]string{"--retry-failed", path, "--filter", "something"}, "--filter"},
		{[]string{"--retry-failed", path, "--resume", path}, "one report"},
		{[]string{"--retry-failed", path, "--kubeconfig", filepath.Join(root, "missing")}, "load Kubernetes context"},
		{[]string{"--resume", path, "--retry-failed"}, "missing from the current configuration"},
		{[]string{"--retry-failed", "--resume", path}, "missing from the current configuration"},
	} {
		err := runCLI(t.Context(), append([]string{"run"}, tc.args...), root, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: want %q, got %v", tc.args, tc.want, err)
		}
	}
}

func TestRetryCompletedRun(t *testing.T) {
	path, _, report := interruptedReport(t)
	w := report.Results.Extra["workloads"].([]workloadResult)[:2]
	report.Results.Extra["workloads"] = w
	report.Results.Extra["cancelled"] = false
	report.Results.Tests = report.Results.Tests[:2]
	report.Results.Summary = summarize(report.Results.Tests)
	report.Results.Errors = nil
	if err := writeJSON(path, report); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeConfig(t, root, `tests:
- {name: pass, image: worker:v1, command: [test], report: junit}
- {name: fail, image: worker:v2, command: [test], report: junit}
`)
	args := []string{"run", "--resume", path, "--retry-failed"}
	if err := runCLI(t.Context(), args, root, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "inputs changed") {
		t.Fatalf("combined retry did not check the worker image: %v", err)
	}
	w[1].Status = "pass"
	report.Results.Tests[1].Status = "passed"
	report.Results.Summary = summarize(report.Results.Tests)
	if err := writeJSON(path, report); err != nil {
		t.Fatal(err)
	}
	if err := runCLI(t.Context(), []string{"run", "--retry-failed", path}, root, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "no failed workloads") {
		t.Fatalf("empty selection: %v", err)
	}
}

func TestRetryPlainFailFastResume(t *testing.T) {
	path, cfg, report := interruptedReport(t)
	w := report.Results.Extra["workloads"].([]workloadResult)
	w[3].Status, w[3].Reason = "not_run", "fail-fast"
	report.Results.Extra["workloads"] = append(w[:2], w[3])
	report.Results.Extra["cancelled"] = false
	report.Results.Tests = report.Results.Tests[:2]
	report.Results.Summary = summarize(report.Results.Tests)
	report.Results.Errors = nil
	if err := writeJSON(path, report); err != nil {
		t.Fatal(err)
	}
	p, err := readResume(path, false)
	if err != nil {
		t.Fatal(err)
	}
	tests, err := p.selection(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := p.pending(tests)
	if err != nil || len(pending) != 1 || pending[0].Name != "blocked" || len(p.kept) != 2 || summarize(p.Results.Tests).Failed != 1 {
		t.Fatalf("plain resume: pending %v, kept %v, err %v", pending, p.kept, err)
	}
}

func TestRetryCombined(t *testing.T) {
	path, cfg, _ := interruptedReport(t)
	// Declare unfinished work before the slow failure.
	cfg.Tests[1], cfg.Tests[3] = cfg.Tests[3], cfg.Tests[1]
	for _, order := range []string{"declared", "shortest", "longest"} {
		p, err := readResume(path, true)
		if err != nil {
			t.Fatal(err)
		}
		tests, err := p.selection(cfg)
		if err != nil {
			t.Fatal(err)
		}
		pending, err := p.pending(tests)
		if err != nil {
			t.Fatal(err)
		}
		orderWorkloads(pending, order, true, durationHistory{"fail": {100}, "error": {10}})
		if len(pending) != 3 || pending[0].Name != "fail" || len(p.kept) != 1 || p.kept[0].Name != "pass" {
			t.Fatalf("%s: got %v, kept %v", order, pending, p.kept)
		}
		var r ctrfReport
		var finished []workloadResult
		for _, test := range pending {
			finished = append(finished, workloadResult{Name: test.Name, Status: "pass"})
			r.Results.Tests = append(r.Results.Tests, testCase{Suite: []string{test.Name}, Status: "passed"})
		}
		r.Results.Extra = map[string]any{"workloads": finished}
		p.merge(&r)
		if r.Results.Summary.Passed != 4 || r.Results.Summary.Tests != 4 || len(r.Results.Errors) != 0 ||
			r.Results.Extra["resumedFrom"] != "old" || len(r.Results.Extra["workloads"].([]workloadResult)) != 4 {
			t.Fatalf("previous failure counted again: %+v", r.Results)
		}
	}
}

func TestRetryOrderingConstraints(t *testing.T) {
	tests := []testConfig{
		{Name: "high", Priority: 1}, {Name: "waiting"}, {Name: "retry", retry: true},
		{Name: "exclusive", Exclusive: true}, {Name: "last", retry: true},
	}
	orderWorkloads(tests, "", false, nil)
	for i, want := range []string{"high", "retry", "waiting", "exclusive", "last"} {
		if tests[i].Name != want {
			t.Fatalf("position %d: got %q, want %q", i, tests[i].Name, want)
		}
	}
}

func TestResumeRejectsUnrelatedExecutionError(t *testing.T) {
	path, _, report := interruptedReport(t)
	report.Results.Extra["cancelled"] = false
	if err := writeJSON(path, report); err != nil {
		t.Fatal(err)
	}
	if _, err := readResume(path, false); err == nil {
		t.Fatal("treated an execution error as cancellation")
	}
}

func TestResumeAfterFinalCleanup(t *testing.T) {
	// Ctrl+C during the final cleanup can leave no work to start.
	_, cfg, report := interruptedReport(t)
	report.Results.Extra["workloads"] = report.Results.Extra["workloads"].([]workloadResult)[:2]
	report.Results.Tests = report.Results.Tests[:2]
	report.Results.Errors = report.Results.Errors[1:]
	report.Results.Summary = summarize(report.Results.Tests)
	root := t.TempDir()
	writeConfig(t, root, `tests:
- {name: pass, image: worker:v1, command: [test], report: junit}
- {name: fail, image: worker:v1, command: [test], report: junit}
`)
	writePodFile(t, root, "kubeconfig", `apiVersion: v1
kind: Config
current-context: local
clusters: [{name: local, cluster: {server: "http://127.0.0.1:1"}}]
contexts: [{name: local, context: {cluster: local, user: tester}}]
users: [{name: tester, user: {}}]
`)
	results := filepath.Join(root, ".peira", "results")
	if err := os.MkdirAll(results, 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(results, "run-old")
	if err := os.Rename(cfg.root, dir); err != nil {
		t.Fatal(err)
	}
	if err := (runOutput{dir: dir, temporary: true}).writeReport(report); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	args := []string{"run", "--resume", filepath.Join(dir, "report.json"), "--kubeconfig", filepath.Join(root, "kubeconfig")}
	err := runCLI(t.Context(), args, root, &out, io.Discard)
	if err == nil || err == errRunCancelled || !strings.Contains(out.String(), "1 passed, 1 failed, 0 skipped, 0 run errors") {
		t.Fatalf("retained failure: %v %s", err, out.String())
	}
	logs, _ := filepath.Glob(filepath.Join(results, "run-*", "test-1", "test.log"))
	if len(logs) != 2 {
		t.Fatalf("resume lost original evidence: %v", logs)
	}
}

func TestResumeEvidence(t *testing.T) {
	path, cfg, _ := interruptedReport(t)
	p, err := readResume(path, false)
	if err != nil {
		t.Fatal(err)
	}
	tests, err := p.selection(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := p.pending(tests)
	if err != nil {
		t.Fatal(err)
	}
	p.kept[0].ArtifactDir = "../test-1"
	if err := p.carryEvidence(t.TempDir(), len(pending)); err == nil {
		t.Fatal("accepted artifact directory outside the source run")
	}
	p.kept[0].ArtifactDir = "test-1"
	if err := os.RemoveAll(filepath.Join(p.dir, "test-2")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := p.carryEvidence(dir, len(pending)); err != nil {
		t.Fatal(err)
	}
	if p.kept[1].ArtifactDir != "" {
		t.Fatal("advertised expired evidence")
	}
	if err := os.RemoveAll(filepath.Join(p.dir, "test-1")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, p.kept[0].ArtifactDir, "test.log")); err != nil || string(data) != "pass" {
		t.Fatalf("retained file lost after cleanup: %q %v", data, err)
	}
}

func TestRunCancellation(t *testing.T) {
	cfg := config{Concurrency: 1, Timeout: time.Minute}
	for _, tc := range []struct {
		cause     error
		cancelled bool
	}{
		{context.Canceled, true}, {context.DeadlineExceeded, false},
	} {
		ctx, stop := context.WithCancel(t.Context())
		if tc.cancelled {
			stop()
		} else {
			defer stop()
			cfg.Timeout = -time.Second
		}
		report := (cluster{}).run(ctx, cfg, []testConfig{{Name: "waiting"}}, t.TempDir(), io.Discard, false)
		w := report.Results.Extra["workloads"].([]workloadResult)[0]
		if (report.Results.Extra["cancelled"] == true) != tc.cancelled || (w.Reason == "cancelled") != tc.cancelled || w.Admitted != 0 {
			t.Fatalf("%v: %+v", tc.cause, report.Results)
		}
	}
}
