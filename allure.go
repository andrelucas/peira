package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	allureResultsDir = "allure-results"
	allureReportDir  = "allure-report"
)

type allureLive struct {
	dir       string
	bin       string
	stderr    io.Writer
	cancel    context.CancelFunc
	done      chan struct{}
	watchErr  error
	exportErr error
}

func startAllureLive(ctx context.Context, dir string, stderr io.Writer) (*allureLive, error) {
	bin, err := exec.LookPath("allure")
	if err != nil {
		return nil, fmt.Errorf("--allure-live requires Allure Report 3 on PATH: %w", err)
	}
	if err := os.Mkdir(filepath.Join(dir, allureResultsDir), 0700); err != nil {
		return nil, fmt.Errorf("create Allure results directory: %w", err)
	}
	watchCtx, cancel := context.WithCancel(ctx)
	watch := exec.CommandContext(watchCtx, bin, "watch", allureResultsDir, "--output", allureReportDir,
		"--host", "127.0.0.1", "--preserve", "--no-new-only")
	watch.Dir, watch.Stdout, watch.Stderr = dir, stderr, stderr
	watch.WaitDelay = 3 * time.Second
	if err := watch.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start Allure live viewer: %w", err)
	}
	a := &allureLive{dir: dir, bin: bin, stderr: stderr, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(a.done)
		err := watch.Wait()
		if watchCtx.Err() == nil {
			if err == nil {
				err = errors.New("process exited before Peira finished")
			}
			a.watchErr = fmt.Errorf("Allure live viewer: %w", err)
		}
	}()
	return a, nil
}

func (a *allureLive) stop() {
	a.cancel()
	<-a.done
}

func (a *allureLive) finish(ctx context.Context, stdout io.Writer) error {
	a.stop()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	generate := exec.CommandContext(ctx, a.bin, "generate", allureResultsDir, "--output", allureReportDir, "--clean")
	generate.Dir, generate.Stdout, generate.Stderr = a.dir, a.stderr, a.stderr
	err := generate.Run()
	if err != nil {
		err = fmt.Errorf("generate final Allure report: %w", err)
	} else {
		fmt.Fprintf(stdout, "Allure report: %s\n", filepath.Join(a.dir, allureReportDir))
	}
	return errors.Join(a.watchErr, a.exportErr, err)
}

func (a *allureLive) publish(cases []testCase, message string) {
	for _, test := range cases {
		labels := make([]map[string]string, 0, 3)
		for i, label := range []string{"parentSuite", "suite", "subSuite"} {
			if i < len(test.Suite) {
				value := test.Suite[i]
				if i == 2 {
					value = strings.Join(test.Suite[i:], " / ")
				}
				labels = append(labels, map[string]string{"name": label, "value": value})
			}
		}
		status := test.Status
		if status == "pending" || status == "other" {
			status = "unknown"
		}
		id := rand.Text()
		result := map[string]any{
			"uuid": id, "testCaseId": test.TestID, "fullName": strings.Join(test.Suite, " / ") + " / " + test.Name,
			"name": test.Name, "status": status, "stage": "finished", "labels": labels,
		}
		if test.Message != "" || test.Trace != "" {
			result["statusDetails"] = map[string]string{"message": test.Message, "trace": test.Trace}
		}
		if test.Duration != nil {
			result["parameters"] = []map[string]any{{"name": "Duration (ms)", "value": strconv.FormatInt(*test.Duration, 10), "excluded": true}}
		}
		a.writeResult(id+"-result.json", result)
	}
	if message != "" {
		a.writeResult(rand.Text()+"-globals.json", map[string]any{"errors": []map[string]string{{"message": message}}})
	}
}

func (a *allureLive) writeResult(name string, result any) {
	if a.exportErr != nil {
		return
	}
	path := filepath.Join(a.dir, allureResultsDir, name)
	temporary := path + ".tmp"
	defer os.Remove(temporary)
	err := writeJSON(temporary, result)
	if err == nil {
		err = os.Rename(temporary, path)
	}
	if err != nil {
		a.exportErr = fmt.Errorf("export Allure result: %w", err)
	}
}
