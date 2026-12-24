package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

// Decode only the original selection and the evidence needed for the next attempt.
type resumePlan struct {
	ReportFormat string
	RunID        string
	Results      struct {
		Tool   reportTool
		Tests  []testCase
		Errors []reportError
		Extra  struct {
			Workloads                                []workloadResult
			KubeContext, DebugStatus, ReplayOf, Root string
			Cancelled                                *bool
		}
	}
	dir         string
	prior       map[string]workloadResult
	kept        []workloadResult
	retryFailed bool
}

func (w workloadResult) failed() bool {
	return w.Status == "fail" || w.FirstFailure != nil
}

func readResume(path string, retryFailed bool) (*resumePlan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := &resumePlan{dir: filepath.Dir(path), prior: make(map[string]workloadResult), retryFailed: retryFailed}
	if err := json.Unmarshal(data, p); err != nil {
		return nil, err
	}
	extra := p.Results.Extra
	if p.ReportFormat != "CTRF" || p.RunID == "" || p.Results.Tool.Name != "peira" || extra.KubeContext == "" ||
		len(extra.Workloads) == 0 || extra.DebugStatus != "" || extra.ReplayOf != "" {
		return nil, errors.New("expected a report from peira run")
	}
	cancelled := extra.Cancelled != nil && *extra.Cancelled
	// Older reports marked interruption only in the execution error.
	interrupted := map[string]bool{}
	if extra.Cancelled == nil {
		for _, e := range p.Results.Errors {
			if e.Extra["stage"] == "execution" {
				switch e.Message {
				case "context canceled", "interrupt signal received", "terminated signal received":
					cancelled = true
				}
			}
			if name, ok := e.Extra["workload"].(string); ok && strings.Contains(e.Message, "context canceled") {
				interrupted[name] = true
			}
		}
	}
	var failed, stopped bool
	for _, w := range extra.Workloads {
		if _, ok := p.prior[w.Name]; w.Name == "" || ok || w.Image != "" || len(w.Command) != 0 {
			return nil, fmt.Errorf("invalid or duplicate configured workload %q", w.Name)
		}
		if interrupted[w.Name] && (w.Status == "error" || w.Status == "blocked") {
			w.Reason = "cancelled"
		}
		failed = failed || w.failed()
		stopped = stopped || w.Status == "not_run" && w.Reason == "fail-fast"
		p.prior[w.Name] = w
	}
	if !cancelled && !stopped && !(retryFailed && failed) {
		if retryFailed {
			return nil, errors.New("no failed workloads in the recorded run")
		}
		return nil, errors.New("the recorded run was neither cancelled nor stopped by fail-fast")
	}
	return p, nil
}

func (p *resumePlan) selection(cfg config) ([]testConfig, error) {
	// The recorded names replace all selectors, including today's default group.
	cfg.DefaultGroup = ""
	tests, err := selectTests(cfg, "", "", "")
	if err != nil {
		return nil, err
	}
	tests = slices.DeleteFunc(tests, func(t testConfig) bool {
		_, ok := p.prior[t.Name]
		return !ok
	})
	if len(tests) != len(p.prior) {
		for name := range p.prior {
			if !slices.ContainsFunc(tests, func(t testConfig) bool { return t.Name == name }) {
				return nil, fmt.Errorf("recorded workload %q is missing from the current configuration", name)
			}
		}
	}
	return tests, nil
}

// Driver cases have no static worker template. Identify the declared commands
// and their file inputs, including the program, scripts and input manifests.
func (test testConfig) driverFingerprint(root string) (string, error) {
	hash := sha256.New()
	for _, args := range [][]string{test.Driver, test.Renderer} {
		if err := json.NewEncoder(hash).Encode(args); err != nil {
			return "", err
		}
		for i, arg := range args {
			if i == 0 && !strings.ContainsRune(arg, os.PathSeparator) {
				arg, _ = exec.LookPath(arg)
			}
			if !filepath.IsAbs(arg) {
				arg = filepath.Join(root, arg)
			}
			info, err := os.Stat(arg)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			digest, err := fileFingerprint(arg)
			if err != nil {
				return "", err
			}
			fmt.Fprintln(hash, i, digest)
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func (p *resumePlan) pending(tests []testConfig) ([]testConfig, error) {
	cases := make(map[string][]testCase)
	for _, c := range p.Results.Tests {
		if len(c.Suite) == 0 || p.prior[c.Suite[0]].Name == "" {
			return nil, fmt.Errorf("test %q has no recorded workload", c.Name)
		}
		cases[c.Suite[0]] = append(cases[c.Suite[0]], c)
	}
	p.Results.Tests = nil
	keep := make(map[string]bool)
	var pending []testConfig
	for _, test := range tests {
		w := p.prior[test.Name]
		switch {
		case w.TemplateSHA256 == "":
			return nil, fmt.Errorf("workload %q has no recorded input fingerprint", test.Name)
		case w.TemplateSHA256 != test.templateHash || w.Format != test.Report || w.Exclusive != test.Exclusive:
			return nil, fmt.Errorf("workload %q: template, image or driver inputs changed", test.Name)
		case w.Fixture != test.fixtureName() || (len(test.Renderer) == 0 && w.FixtureSHA256 != test.fixtureHash):
			return nil, fmt.Errorf("workload %q: fixture changed", test.Name)
		case !reflect.DeepEqual(w.Selection, test.selection):
			return nil, fmt.Errorf("workload %q: selected roots or binary changed", test.Name)
		}
		test.retry = p.retryFailed && w.failed()
		run := test.retry
		switch w.Status {
		case "pass", "fail", "skip":
			counts := summarize(cases[test.Name])
			if w.Finished == 0 || counts.Tests == 0 || (counts.Failed > 0) != (w.Status == "fail") {
				return nil, fmt.Errorf("workload %q has inconsistent recorded outcomes", test.Name)
			}
		case "blocked", "error", "not_run":
			run = run || w.Status == "not_run" || w.Admitted == 0 || w.Reason == "cancelled"
		default:
			return nil, fmt.Errorf("workload %q has unknown status %q", w.Name, w.Status)
		}
		if run {
			// An incomplete worker may have reported a failure before writing
			// its final report. Only an explicit retry can replace it.
			if failure := w.FirstFailure; failure != nil && !test.retry {
				p.Results.Errors = append(p.Results.Errors, reportError{
					Message: fmt.Sprintf("%s failed before cancellation in run %s", failure.Test, p.RunID),
					Extra:   map[string]any{"stage": w.Name, "firstFailure": failure, "originRunId": p.RunID},
				})
			}
			if len(test.Driver) == 0 && w.ImageDigest != "" {
				if err := test.planWorkerImage(w, ""); err != nil {
					return nil, fmt.Errorf("workload %q: %w", w.Name, err)
				}
			}
			pending = append(pending, test)
			continue
		}
		keep[w.Name] = true
		if w.OriginRunID == "" {
			w.OriginRunID = p.RunID
		}
		p.kept = append(p.kept, w)
		p.Results.Tests = append(p.Results.Tests, cases[w.Name]...)
	}
	p.Results.Errors = slices.DeleteFunc(p.Results.Errors, func(e reportError) bool {
		if name, ok := e.Extra["workload"].(string); ok {
			return !keep[name]
		}
		return e.Extra["stage"] == "execution"
	})
	return pending, nil
}

// New work gets test-1 through test-N. Reuse immutable files after that
// range so a later clean of either attempt leaves the other intact.
func (p *resumePlan) carryEvidence(dir string, pending int) error {
	for i := range p.kept {
		w := &p.kept[i]
		if w.ArtifactDir == "" {
			continue
		}
		if !workloadPath.MatchString(w.ArtifactDir) || filepath.Base(w.ArtifactDir) != w.ArtifactDir {
			return fmt.Errorf("invalid artifact directory for %q", w.Name)
		}
		source := filepath.Join(p.dir, w.ArtifactDir)
		name := fmt.Sprintf("test-%d", pending+i+1)
		if _, err := os.Lstat(source); os.IsNotExist(err) {
			// Temporary files may have expired before the caller resumed.
			w.ArtifactDir = ""
			continue
		}
		err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(source, path)
			if err != nil {
				return err
			}
			target := filepath.Join(dir, name, rel)
			if entry.IsDir() {
				return os.Mkdir(target, 0700)
			}
			if !entry.Type().IsRegular() || rel == "." {
				return fmt.Errorf("unexpected artifact %q", path)
			}
			if os.Link(path, target) == nil {
				return nil
			}
			// Custom output directories can be on a different filesystem.
			in, err := os.Open(path)
			if err != nil {
				return err
			}
			defer in.Close()
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, in)
			return errors.Join(err, out.Close())
		})
		if err != nil {
			return fmt.Errorf("retain evidence for %q: %w", w.Name, err)
		}
		w.ArtifactDir = name
	}
	return nil
}

func (p *resumePlan) merge(report *ctrfReport) {
	r := &report.Results
	r.Extra["resumedFrom"] = p.RunID
	r.Extra["workloads"] = append(r.Extra["workloads"].([]workloadResult), p.kept...)
	r.Tests = append(r.Tests, p.Results.Tests...)
	r.Errors = append(r.Errors, p.Results.Errors...)
	counts := summarize(r.Tests)
	counts.Start, counts.Stop = r.Summary.Start, r.Summary.Stop
	r.Summary = counts
}
