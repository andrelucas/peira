package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

const (
	allureResultsDir  = "allure-results"
	allureReportDir   = "allure-report"
	allureConfigFile  = ".allure.json"
	allureHistoryFile = "allure-history.jsonl"
)

type allureLive struct {
	dir       string
	history   string
	bin       string
	stderr    io.Writer
	cancel    context.CancelFunc
	done      chan struct{}
	watchErr  error
	exportErr error
}

func startAllureLive(ctx context.Context, dir string, port int, stderr io.Writer) (*allureLive, error) {
	bin, err := exec.LookPath("allure")
	if err != nil {
		return nil, fmt.Errorf("--allure-live requires Allure Report 3 on PATH: %w", err)
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve Allure run directory: %w", err)
	}
	if err := os.Mkdir(filepath.Join(dir, allureResultsDir), 0700); err != nil {
		return nil, fmt.Errorf("create Allure results directory: %w", err)
	}
	history := filepath.Join(filepath.Dir(dir), allureHistoryFile)
	config := filepath.Join(dir, allureConfigFile)
	if err := writeJSON(config, map[string]any{"historyPath": history, "appendHistory": false}); err != nil {
		return nil, fmt.Errorf("write Allure watcher configuration: %w", err)
	}
	args := []string{"watch", allureResultsDir, "--output", allureReportDir,
		"--config", config, "--host", "127.0.0.1", "--preserve", "--no-new-only"}
	if port != 0 {
		args = append(args, "--port", strconv.Itoa(port))
	}
	watchCtx, cancel := context.WithCancel(ctx)
	watch := exec.CommandContext(watchCtx, bin, args...)
	watch.Dir, watch.Stdout, watch.Stderr = dir, stderr, stderr
	watch.WaitDelay = 3 * time.Second
	if err := watch.Start(); err != nil {
		cancel()
		os.Remove(config)
		return nil, fmt.Errorf("start Allure live viewer: %w", err)
	}
	a := &allureLive{dir: dir, history: history, bin: bin, stderr: stderr, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(a.done)
		defer os.Remove(config)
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
	err := a.generate(ctx)
	if err == nil {
		fmt.Fprintf(stdout, "Allure report: %s\n", filepath.Join(a.dir, allureReportDir, "index.html"))
	}
	return errors.Join(a.watchErr, a.exportErr, err)
}

func (a *allureLive) generate(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	lock := flock.New(a.history + ".lock")
	if _, err := lock.TryLockContext(ctx, 100*time.Millisecond); err != nil {
		return fmt.Errorf("lock Allure history: %w", err)
	}
	defer lock.Close()

	// Allure rewrites the history in place. Let it update a copy and publish the
	// complete file so running viewers can keep reading the last saved history.
	staged, err := os.CreateTemp(a.dir, ".allure-history-*.jsonl")
	if err != nil {
		return fmt.Errorf("stage Allure history: %w", err)
	}
	defer os.Remove(staged.Name())
	previousSize, err := copyAllureHistory(staged, a.history)
	if err := errors.Join(err, staged.Close()); err != nil {
		return fmt.Errorf("copy Allure history: %w", err)
	}

	config := filepath.Join(a.dir, allureConfigFile)
	if err := writeJSON(config, map[string]any{
		"historyPath": staged.Name(),
		"plugins":     map[string]any{"awesome": map[string]any{"options": map[string]bool{"singleFile": true}}},
	}); err != nil {
		return fmt.Errorf("write final Allure configuration: %w", err)
	}
	defer os.Remove(config)
	generate := exec.CommandContext(ctx, a.bin, "generate", allureResultsDir,
		"--config", config, "--output", allureReportDir, "--clean")
	generate.Dir, generate.Stdout, generate.Stderr = a.dir, a.stderr, a.stderr
	if err := generate.Run(); err != nil {
		return fmt.Errorf("generate final Allure report: %w", err)
	}
	info, err := os.Stat(staged.Name())
	if err != nil {
		return fmt.Errorf("read updated Allure history: %w", err)
	}
	if info.Size() <= previousSize {
		return errors.New("Allure did not append the run to history")
	}
	if err := os.Rename(staged.Name(), a.history); err != nil {
		return fmt.Errorf("save Allure history: %w", err)
	}
	return nil
}

func copyAllureHistory(dst *os.File, path string) (int64, error) {
	src, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer src.Close()
	decoder, encoder := json.NewDecoder(src), json.NewEncoder(dst)
	for {
		var run map[string]json.RawMessage
		if err := decoder.Decode(&run); errors.Is(err, io.EOF) {
			return dst.Seek(0, io.SeekCurrent)
		} else if err != nil {
			return 0, err
		}
		if timestamp, tests := run["timestamp"], run["testResults"]; timestamp != nil && tests != nil {
			if err := dateAllureHistory(run, timestamp, tests); err != nil {
				return 0, err
			}
		}
		if err := encoder.Encode(run); err != nil {
			return 0, err
		}
	}
}

func dateAllureHistory(run map[string]json.RawMessage, timestamp, results json.RawMessage) error {
	var date int64
	if err := json.Unmarshal(timestamp, &date); err != nil || date <= 0 {
		return err
	}
	var tests map[string]map[string]json.RawMessage
	if err := json.Unmarshal(results, &tests); err != nil {
		return err
	}
	changed := false
	for _, test := range tests {
		if test != nil && (test["stop"] == nil || string(test["stop"]) == "null") {
			test["stop"] = timestamp
			changed = true
		}
	}
	if changed {
		updated, err := json.Marshal(tests)
		if err != nil {
			return err
		}
		run["testResults"] = updated
	}
	return nil
}

func (a *allureLive) publish(cases []testCase, message string) {
	collected := time.Now().UnixMilli()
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
			"name": test.Name, "status": status, "stage": "finished", "labels": labels, "stop": collected,
		}
		if test.Message != "" || test.Trace != "" {
			result["statusDetails"] = map[string]string{"message": test.Message, "trace": test.Trace}
		}
		if test.Duration != nil {
			result["parameters"] = []map[string]any{{"name": "Duration (ms)", "value": strconv.FormatInt(*test.Duration, 10), "excluded": true}}
			if *test.Duration >= 0 && *test.Duration <= collected {
				result["start"] = collected - *test.Duration
			}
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
