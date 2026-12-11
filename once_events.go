package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	batch "k8s.io/api/batch/v1"
)

func (c cluster) collectOnceJob(ctx context.Context, namespace string, job *batch.Job, test testConfig, dir string) jobResult {
	// Observe the command's terminal status without treating every nonzero exit
	// as an infrastructure error, as with raw Jobs owned by a case driver.
	test.caseJob = true
	collect := c.collectJob
	if test.Evidence {
		collect = c.collectEvidenceJob
	}
	result := collect(ctx, namespace, job, test, dir)
	term := result.termination
	if term == nil {
		result.err = errors.Join(result.err, errors.New("command did not record a termination status"))
	} else if term.Signal != 0 || term.Reason == "OOMKilled" || term.Reason == "ContainerCannotRun" || term.Reason == "StartError" {
		result.err = errors.Join(result.err, fmt.Errorf("command terminated with exit %d, signal %d, reason %s", term.ExitCode, term.Signal, term.Reason))
	}
	if failure := jobFailure(result.condition); failure != nil &&
		(term == nil || term.ExitCode == 0 || result.condition.Reason != "BackoffLimitExceeded") {
		result.err = errors.Join(result.err, failure)
	}
	if test.Events == "test2json" {
		cases, err := readOnceCapture(filepath.Join(dir, "evidence.tar"), result.exitCode)
		result.cases, result.err = cases, errors.Join(result.err, err)
		if term != nil && term.ExitCode != 0 && summarize(cases).Failed == 0 && err == nil {
			result.err = errors.Join(result.err, fmt.Errorf("command exited %d without a failing Go test outcome", term.ExitCode))
		}
		return result
	}
	if term != nil {
		var duration int64
		if !term.StartedAt.IsZero() && !term.FinishedAt.IsZero() {
			duration = max(0, term.FinishedAt.Sub(term.StartedAt.Time).Milliseconds())
		}
		outcome := testCase{Name: test.Name, Status: "passed", Duration: &duration}
		if term.ExitCode != 0 {
			outcome.Status, outcome.Message = "failed", fmt.Sprintf("command exited %d", term.ExitCode)
		}
		result.cases = []testCase{outcome}
	}
	return result
}

func readOnceCapture(path string, exitCode *int32) ([]testCase, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read captured Go events: %w", err)
	}
	defer file.Close()
	archive := tar.NewReader(file)
	var cases []testCase
	var parseErr error
	seen := map[string]bool{}
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return cases, errors.Join(parseErr, fmt.Errorf("read Go capture archive: %w", err))
		}
		name := strings.TrimPrefix(header.Name, "./")
		if name != onceEventsFile && name != onceExitFile {
			continue
		}
		if seen[name] || header.Typeflag != tar.TypeReg {
			return cases, errors.Join(parseErr, fmt.Errorf("invalid or duplicate %s in Go capture archive", name))
		}
		seen[name] = true
		switch name {
		case onceEventsFile:
			cases, err = readGoTestEvents(archive)
			parseErr = errors.Join(parseErr, err)
		case onceExitFile:
			data, err := io.ReadAll(io.LimitReader(archive, 32))
			status, statusErr := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 32)
			if err != nil || statusErr != nil || header.Size > 32 || exitCode == nil || status != int64(*exitCode) {
				parseErr = errors.Join(parseErr, errors.New("Go event capture exit status disagrees with the worker"))
			}
		}
	}
	if !seen[onceEventsFile] || !seen[onceExitFile] {
		parseErr = errors.Join(parseErr, errors.New("incomplete Go event capture"))
	}
	return cases, parseErr
}

type goTestEvent struct {
	Action      string
	Package     string
	Test        string
	ImportPath  string
	FailedBuild string
	Output      string
	Elapsed     float64
}

type goTestPackage struct {
	tests  map[string]string
	failed bool
}

func readGoTestEvents(input io.Reader) ([]testCase, error) {
	var cases []testCase
	var eventErr error
	active := make(map[string]*goTestPackage)
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	scanner.Split(scanCompleteGoEvent)
	for line := 1; scanner.Scan(); line++ {
		var event goTestEvent
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return cases, errors.Join(eventErr, fmt.Errorf("invalid Go test event on line %d: %w", line, err))
		}
		current := active[event.Package]
		switch event.Action {
		case "build-output":
			continue
		case "build-fail":
			eventErr = errors.Join(eventErr, fmt.Errorf("Go build failed for %q", event.ImportPath))
			continue
		case "start":
			if current != nil || event.Test != "" {
				return cases, errors.Join(eventErr, fmt.Errorf("invalid Go package start for %q", event.Package))
			}
			active[event.Package] = &goTestPackage{tests: map[string]string{}}
			continue
		}
		if current == nil {
			return cases, errors.Join(eventErr, fmt.Errorf("Go event %q for package %q without a package start", event.Action, event.Package))
		}
		output, running := current.tests[event.Test]
		switch event.Action {
		case "run":
			if running || event.Test == "" {
				return cases, errors.Join(eventErr, fmt.Errorf("invalid Go test start for %q", event.Test))
			}
			current.tests[event.Test] = ""
		case "output":
			if running {
				current.tests[event.Test] = appendGoOutput(output, event.Output)
			}
		case "pause", "cont", "bench":
		case "pass", "skip", "fail":
			if event.Test == "" {
				delete(active, event.Package)
				if len(current.tests) != 0 {
					eventErr = errors.Join(eventErr, fmt.Errorf("Go package %q ended with unfinished tests", event.Package))
				}
				if event.Action == "fail" && (!current.failed || event.FailedBuild != "") {
					eventErr = errors.Join(eventErr, fmt.Errorf("Go package %q failed outside a completed named test", event.Package))
				}
				continue
			}
			if !running {
				return cases, errors.Join(eventErr, fmt.Errorf("Go test %q ended without a start", event.Test))
			}
			delete(current.tests, event.Test)
			milliseconds := math.Round(event.Elapsed * 1000)
			if milliseconds < 0 || milliseconds >= math.MaxInt64 {
				return cases, errors.Join(eventErr, fmt.Errorf("invalid Go test duration for %q", event.Test))
			}
			duration := int64(milliseconds)
			outcome := testCase{Name: event.Test, Status: "passed", Duration: &duration}
			if event.Package != "" {
				outcome.Suite = []string{event.Package}
			}
			if event.Action == "skip" {
				outcome.Status = "skipped"
			}
			if event.Action == "fail" {
				current.failed = true
				outcome.Status, outcome.Message = "failed", strings.TrimSpace(output)
			}
			cases = append(cases, outcome)
		default:
			return cases, errors.Join(eventErr, fmt.Errorf("unknown Go test action %q on line %d", event.Action, line))
		}
	}
	if err := scanner.Err(); err != nil {
		eventErr = errors.Join(eventErr, fmt.Errorf("read Go test event stream: %w", err))
	}
	if len(active) != 0 {
		eventErr = errors.Join(eventErr, errors.New("Go event stream ended with unfinished packages"))
	}
	if len(cases) == 0 && eventErr == nil {
		eventErr = errors.New("Go event stream contains no named test outcomes")
	}
	return cases, eventErr
}

func scanCompleteGoEvent(data []byte, atEOF bool) (int, []byte, error) {
	if atEOF && len(data) != 0 && !bytes.Contains(data, []byte{'\n'}) {
		return 0, nil, errors.New("truncated Go test event")
	}
	return bufio.ScanLines(data, atEOF)
}
