package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	runtimeDebug "runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var errRunCancelled = errors.New("Peira run cancelled")

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := runCLI(ctx, os.Args[1:], ".", os.Stdout, os.Stderr)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, errRunCancelled) {
			os.Exit(130)
		}
		os.Exit(1)
	}
}

func runCLI(ctx context.Context, args []string, root string, stdout, stderr io.Writer) error {
	if len(args) == 0 || len(args) == 1 && (isHelp(args[0]) || args[0] == "help") {
		fmt.Fprint(stdout, rootHelp)
		return nil
	}
	if args[0] == "help" {
		topic := strings.Join(args[1:], " ")
		switch topic {
		case "-h", "--help", "-help":
			fmt.Fprint(stdout, rootHelp)
			return nil
		case "run", "clean", "once", "debug", "debug attach", "job", "job start", "job await", "version":
			args = append(strings.Fields(topic), "--help")
		default:
			return fmt.Errorf("unknown help topic %q. Run 'peira -h' to see available commands", topic)
		}
	}
	switch args[0] {
	case "clean":
		if len(args) == 2 && isHelp(args[1]) {
			fmt.Fprintln(stdout, "Usage: peira clean\n\nRemove temporary files from completed runs in .peira/results, keeping report.json.")
			return nil
		}
		if len(args) != 1 {
			return errors.New("usage: peira clean")
		}
		return cleanResults(filepath.Join(root, ".peira", "results"))
	case "once":
		return runOnceCLI(ctx, args[1:], root, stdout)
	case "job":
		return runJobCLI(ctx, args[1:], os.Stdin, stdout)
	case "debug":
		if len(args) > 1 && args[1] == "attach" {
			return runAttachCLI(ctx, args[2:], stdout)
		}
	case "version", "--version":
		if len(args) == 2 && isHelp(args[1]) {
			fmt.Fprint(stdout, versionHelp)
			return nil
		}
		if len(args) != 1 {
			return errors.New("usage: peira version")
		}
		info, _ := runtimeDebug.ReadBuildInfo()
		fmt.Fprintln(stdout, formatVersion(info))
		return nil
	case "run":
	default:
		return fmt.Errorf("unknown command %q. Run 'peira -h' to see available commands", args[0])
	}
	flags := flag.NewFlagSet("peira "+args[0], flag.ContinueOnError)
	group := flags.String("group", "", "run a named group")
	filter := flags.String("filter", "", "select test names containing this text")
	label := flags.String("label", "", "select tests with this label")
	workload := flags.String("workload", "", "select an exact workload name")
	rootName := flags.String("root", "", "select an exact root from the workload inventory")
	replay := flags.String("replay", "", "path to a prior Peira report for replay of one workload's selection")
	failFast := flags.Bool("fail-fast", false, "stop admitting queued workloads after a failure")
	kubeconfig := flags.String("kubeconfig", "", "path to a kubeconfig file")
	contextName := flags.String("context", "", "kubeconfig context")
	output := flags.String("output", filepath.Join(root, ".peira", "results"), "parent directory for run reports")
	var debugger, debugJob string
	var localPort int
	var debugTimeout time.Duration
	var debugJSON bool
	var debugAttach bool
	var ui bool
	var order string
	var resume, retryReport string
	var retryFailed bool
	debugging := args[0] == "debug"
	help := runHelp
	if debugging {
		help = debugHelp
		flags.StringVar(&debugger, "debugger", "", "configured debugger profile")
		flags.StringVar(&debugJob, "job", "", "Job name to debug in a case")
		flags.IntVar(&localPort, "local-port", 0, "local loopback port (0 allocates a free port)")
		flags.DurationVar(&debugTimeout, "session-timeout", 30*time.Minute, "debug time after the worker is ready")
		flags.BoolVar(&debugJSON, "json", false, "write debugger events as JSON lines")
		flags.BoolVar(&debugAttach, "attach", false, "run normally with optional live debugger attachment")
	} else {
		flags.BoolVar(&ui, "ui", false, "watch workload progress and logs in the terminal")
		flags.Func("resume", "finish a stopped selection from a Peira `report.json`", func(path string) error {
			if path == "" {
				return errors.New("provide the path to report.json")
			}
			resume = path
			return nil
		})
		// With --resume the two flags share one path. Give flag.Parse an
		// explicit empty argument for the bare --retry-failed switch.
		for i, arg := range args {
			if (arg == "--retry-failed" || arg == "-retry-failed") && (i+1 == len(args) || strings.HasPrefix(args[i+1], "-")) {
				args = slices.Clone(args)
				args[i] += "="
			}
		}
		flags.Func("retry-failed", "retry failed workloads from `report.json` (omit path with --resume)", func(path string) error {
			retryFailed, retryReport = true, path
			return nil
		})
		flags.Func("order", "workload order: longest, shortest or declared (default longest, shortest with --fail-fast)", func(value string) error {
			switch value {
			case "longest", "shortest", "declared":
				order = value
				return nil
			}
			return errors.New("choose longest, shortest or declared")
		})
	}
	if err := parseCLIFlags(flags, args[1:], stdout, help); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	if debugging && (*workload == "" || localPort < 0 || localPort > 65535 || debugTimeout <= 0) {
		return errors.New("debug requires --workload, a valid local port, and a positive session timeout")
	}
	if retryFailed && retryReport == "" && resume == "" {
		return errors.New("--retry-failed requires a report.json path or --resume REPORT")
	}
	if retryReport != "" && resume != "" {
		return errors.New("supply one report with --resume REPORT --retry-failed")
	}
	if (resume != "" || retryFailed) && (*workload != "" || *rootName != "" || *replay != "" || *group != "" || *filter != "" || *label != "") {
		return errors.New("--resume and --retry-failed supply the selection and cannot be combined with --group, --filter, --label, --workload, --root or --replay")
	}
	if (*rootName != "" || *replay != "") && *workload == "" {
		return errors.New("--root and --replay require --workload")
	}
	if *workload != "" && (*group != "" || *filter != "" || *label != "") {
		return errors.New("--workload is an alternative to --group, --filter, and --label")
	}
	cfg, err := loadConfig(root)
	if err != nil {
		return err
	}
	durations := filepath.Join(root, ".peira", "results", "durations.json")
	var prior *resumePlan
	var retryOf string
	var tests []testConfig
	if path := cmp.Or(resume, retryReport); path != "" {
		source, err := readResume(path, retryFailed)
		if err != nil {
			return fmt.Errorf("read run %q: %w", path, err)
		}
		if resume != "" {
			prior = source
			*rootName = prior.Results.Extra.Root
		} else {
			// A fresh retry uses only names. No earlier outcomes or inputs
			// belong to a run of the current build.
			retryOf = source.RunID
			for name, w := range source.prior {
				if !w.failed() {
					delete(source.prior, name)
				}
			}
			if len(source.prior) == 0 {
				return errors.New("no failed workloads in the recorded run")
			}
		}
		tests, err = source.selection(cfg)
		if err != nil {
			return err
		}
	} else if *workload == "" {
		tests, err = selectTests(cfg, *group, *filter, *label)
		if err != nil {
			return err
		}
	} else {
		index := slices.IndexFunc(cfg.Tests, func(test testConfig) bool { return test.Name == *workload })
		if index < 0 {
			return fmt.Errorf("no workload named %q", *workload)
		}
		tests = []testConfig{cfg.Tests[index]}
	}
	if !debugging && *rootName == "" && *replay == "" {
		cfg.observed = make(map[string]int64)
	}
	var debug *debugSession
	if debugging {
		name, profile, err := tests[0].debugger(debugger, debugJob, *replay != "", debugAttach)
		if err != nil {
			return err
		}
		debug = &debugSession{profile: profile, name: name, job: debugJob, localPort: localPort,
			startup: cfg.Timeout, duration: debugTimeout, attach: debugAttach}
		if debugJSON {
			debug.events = stdout
			stdout = stderr
		}
	}
	fixtures := map[string]string{}
	for i := range tests {
		test := &tests[i]
		if test.Pod != "" {
			if err := test.loadPod(root); err != nil {
				return fmt.Errorf("test %q Pod file %s: %w", test.Name, test.Pod, err)
			}
		}
		if err := test.loadSelection(root, *rootName); err != nil {
			return fmt.Errorf("test %q inventory %q: %w", test.Name, test.Inventory, err)
		}
		if len(test.Driver) == 0 {
			test.templateHash, err = test.templateFingerprint()
		} else {
			test.templateHash, err = test.driverFingerprint(root)
		}
		if err != nil {
			return fmt.Errorf("fingerprint test %q template: %w", test.Name, err)
		}
		if test.Fixture != "" {
			digest, ok := fixtures[test.Fixture]
			if !ok {
				digest, err = fixtureFingerprint(cfg.Fixtures[test.Fixture])
				if err != nil {
					return fmt.Errorf("fingerprint fixture %q: %w", test.Fixture, err)
				}
				fixtures[test.Fixture] = digest
			}
			test.fixtureHash = digest
		}
		if *replay != "" {
			if err := test.loadReplay(*replay, *rootName); err != nil {
				return fmt.Errorf("replay from %q: %w", *replay, err)
			}
		}
	}
	if prior != nil {
		tests, err = prior.pending(tests)
		if err != nil {
			return err
		}
	}
	if len(tests) > 1 {
		var history durationHistory
		if order != "declared" {
			history = readDurations(durations)
		}
		orderWorkloads(tests, order, *failFast, history)
	}
	if slices.ContainsFunc(tests, func(t testConfig) bool { return t.fixtureName() != "" }) {
		if _, err := exec.LookPath("kapp"); err != nil {
			return fmt.Errorf("selected fixtures require kapp: %w", err)
		}
	}
	api, err := openCluster(*kubeconfig, *contextName)
	if err != nil {
		return fmt.Errorf("load Kubernetes context: %w", err)
	}
	var view *runView
	if prior != nil {
		if api.context != prior.Results.Extra.KubeContext {
			return fmt.Errorf("resume requires the recorded Kubernetes context %q", prior.Results.Extra.KubeContext)
		}
		fmt.Fprintf(stdout, "Resuming %s · %d retained, %d to run\n", prior.RunID, len(prior.kept), len(tests))
		for _, w := range prior.kept {
			if w.Status != "pass" && w.Status != "skip" {
				fmt.Fprintf(stdout, "Retained %s  %s (from %s)\n", strings.ToUpper(w.Status), w.Name, w.OriginRunID)
			}
		}
	}
	if ui && len(tests) > 0 {
		view, err = openView(stdout, api, tests)
		if err != nil {
			return err
		}
		defer view.close()
	}
	run, err := startRun(*output, flags)
	if err != nil {
		return err
	}
	if prior != nil {
		if err := prior.carryEvidence(run.dir, len(tests)); err != nil {
			os.RemoveAll(run.dir)
			return err
		}
	}
	if debug != nil {
		ctx = debug.start(ctx)
		defer debug.cancel(nil)
		tests[0].debug = debug
	}
	progress := stdout
	if view != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		view.start(cancel)
		progress = io.Discard
	}
	report := api.run(ctx, cfg, tests, run.dir, progress, *failFast)
	if *rootName != "" {
		report.Results.Extra["root"] = *rootName
	}
	if prior != nil {
		prior.merge(&report)
	}
	if retryOf != "" {
		report.Results.Extra["retryOf"] = retryOf
	}
	if view != nil {
		view.close()
		view.summary(stdout, report)
	}
	summary := report.Results.Summary
	failures := summary.Failed > 0 || len(report.Results.Errors) > 0
	verdict := "passed"
	if failures {
		verdict = "failed"
	}
	if report.Results.Extra["cancelled"] == true {
		verdict = "cancelled"
	}
	if debug != nil {
		cause := context.Cause(ctx)
		if failures && (errors.Is(cause, context.Canceled) || (debug.isActive() && errors.Is(cause, context.DeadlineExceeded))) {
			verdict = "interrupted"
		}
		report.Results.Extra["debugStatus"] = verdict
	}
	path := filepath.Join(run.dir, "report.json")
	if err := run.writeReport(report); err != nil {
		return fmt.Errorf("write combined CTRF report: %w", err)
	}
	if len(cfg.observed) > 0 {
		if err := saveDurations(durations, cfg.observed); err != nil {
			fmt.Fprintf(stderr, "warning: cannot save workload durations: %v\n", err)
		}
	}
	if debugJSON {
		absolutePath, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(debug.events).Encode(map[string]string{
			"event": "debug_finished", "runId": report.RunID, "status": verdict, "report": absolutePath,
		}); err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "Run %s · %d passed, %d failed, %d skipped, %d run errors\nReport: %s\n",
		verdict, summary.Passed, summary.Failed, summary.Skipped, len(report.Results.Errors), path)
	if verdict == "cancelled" {
		return errRunCancelled
	}
	if failures {
		return errors.New("Peira run failed")
	}
	return nil
}

type workloadResult struct {
	jobIdentity
	OriginRunID     string          `json:"originRunId,omitempty"`
	Name            string          `json:"name"`
	Exclusive       bool            `json:"exclusive,omitempty"`
	Namespace       string          `json:"namespace,omitempty"`
	Format          string          `json:"format"`
	Status          string          `json:"status"`
	Reason          string          `json:"reason,omitempty"`
	ExitCode        *int32          `json:"exitCode,omitempty"`
	Admitted        int64           `json:"admitted,omitempty"`
	Collected       int64           `json:"collected,omitempty"`
	Finished        int64           `json:"finished,omitempty"`
	FirstFailure    *liveFailure    `json:"firstFailure,omitempty"`
	Selection       *testSelection  `json:"selection,omitempty"`
	ArtifactDir     string          `json:"artifactDir,omitempty"`
	Fixture         string          `json:"fixture,omitempty"`
	FixtureSHA256   string          `json:"fixtureSha256,omitempty"`
	TemplateSHA256  string          `json:"templateSha256,omitempty"`
	Jobs            []caseJobResult `json:"jobs,omitempty"`
	Image           string          `json:"image,omitempty"`
	Command         []string        `json:"command,omitempty"`
	WorkspaceSHA256 string          `json:"workspaceSha256,omitempty"`
	Log             string          `json:"log,omitempty"`
	Evidence        string          `json:"evidence,omitempty"`
}

type completion struct {
	index      int
	namespace  string
	result     jobResult
	admitted   int64
	collected  int64
	finished   int64
	cleaned    bool
	cleanupErr error
}

func (c cluster) run(parent context.Context, cfg config, tests []testConfig, dir string, stdout io.Writer, failFast bool) ctrfReport {
	started := time.Now()
	runID := strings.ToLower(rand.Text())
	report := ctrfReport{ReportFormat: "CTRF", SpecVersion: "0.3.0", RunID: runID, Results: reportResults{
		Tool: reportTool{Name: "peira"}, Tests: []testCase{}, Extra: map[string]any{"kubeContext": c.context},
	}}
	if cfg.root != "" {
		metadata, stop := context.WithTimeout(parent, time.Second)
		revision, err := exec.CommandContext(metadata, "git", "-C", cfg.root, "rev-parse", "--verify", "HEAD").Output()
		stop()
		if err == nil {
			report.Results.Extra["sourceCommit"] = strings.TrimSpace(string(revision))
		}
	}
	var debug *debugSession
	if len(tests) == 1 {
		debug = tests[0].debug
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if debug != nil {
		ctx, cancel = context.WithCancel(parent)
	} else {
		ctx, cancel = context.WithTimeout(parent, cfg.Timeout)
	}
	defer cancel()
	workloads := make([]workloadResult, len(tests))
	for i, test := range tests {
		workloads[i] = workloadResult{
			Name: test.Name, Exclusive: test.Exclusive, Format: test.Report, Selection: test.selection,
			Fixture: test.fixtureName(), FixtureSHA256: test.fixtureHash, TemplateSHA256: test.templateHash,
		}
		if test.once != nil {
			workloads[i].Image, workloads[i].Command = test.Image, test.Command
			workloads[i].Format = "exit-code"
			if test.Events != "" {
				workloads[i].Format = test.Events
			}
			if test.once.workspace != nil {
				workloads[i].WorkspaceSHA256 = test.once.workspace.digest
			}
		}
		if test.replay != nil && test.replay.runID != "" {
			report.Results.Extra["replayOf"] = test.replay.runID
		}
	}
	var outputMu sync.Mutex
	print := func(format string, args ...any) {
		outputMu.Lock()
		defer outputMu.Unlock()
		fmt.Fprintf(stdout, format, args...)
	}
	if debug != nil {
		debug.runID, debug.print = runID, print
	}
	var admissionClosed atomic.Bool
	closeAdmission := func() {
		if failFast {
			admissionClosed.Store(true)
		}
	}
	addError := func(stage string, err error) {
		report.Results.Errors = append(report.Results.Errors, reportError{Message: err.Error(), Extra: map[string]any{"stage": stage}})
		print("ERROR    %s: %s\n", stage, err)
	}
	record := func(event completion, blocked bool) {
		test, result := tests[event.index], event.result
		counts := summarize(result.cases)
		if result.firstFailure != nil && counts.Failed == 0 && len(result.cases) > 0 {
			result.err = errors.Join(result.err, fmt.Errorf("final report omitted the live failure in %s", result.firstFailure.Test))
		}
		status := "PASS"
		if result.err != nil {
			status = "ERROR"
			if blocked {
				status = "BLOCKED"
			}
			report.Results.Errors = append(report.Results.Errors, reportError{
				Message: result.err.Error(), Extra: map[string]any{"workload": test.Name},
			})
		}
		if counts.Failed > 0 {
			status = "FAIL"
		}
		if counts.Pending > 0 || counts.Other > 0 {
			addError(test.Name, errors.New("report has cases without a terminal outcome"))
			if status == "PASS" {
				status = "ERROR"
			}
		}
		if status == "PASS" && counts.Skipped > 0 && counts.Passed == 0 {
			status = "SKIP"
		}
		if status != "PASS" && status != "SKIP" {
			closeAdmission()
		}
		for _, testCase := range result.cases {
			identity, _ := json.Marshal([]any{test.Name, testCase.Suite, testCase.Name, testCase.TestID})
			testCase.TestID = fmt.Sprintf("%x", sha256.Sum256(identity))
			testCase.Suite = append([]string{test.Name}, testCase.Suite...)
			report.Results.Tests = append(report.Results.Tests, testCase)
		}
		workload := &workloads[event.index]
		workload.jobIdentity = result.identity
		workload.Jobs = result.jobs
		if test.once != nil && workload.ArtifactDir != "" {
			workload.Log = savedArtifact(dir, workload.ArtifactDir, "test.log")
			workload.Evidence = savedArtifact(dir, workload.ArtifactDir, "evidence.tar")
		}
		if result.fixtureHash != "" {
			workload.FixtureSHA256 = result.fixtureHash
		}
		workload.Namespace, workload.Status, workload.ExitCode = event.namespace, strings.ToLower(status), result.exitCode
		if parent.Err() == context.Canceled && result.err != nil && status != "FAIL" {
			workload.Reason = "cancelled"
		}
		workload.Admitted, workload.Collected, workload.FirstFailure = event.admitted, event.collected, result.firstFailure
		test.progress.result(status, result.err, event.collected != 0)
		if result.err != nil {
			print("%-8s %s  %s\n", status, test.Name, result.err)
		} else {
			print("%-8s %s\n", status, test.Name)
		}
	}
	print("Running %d tests on %s, up to %d at a time\n", len(tests), c.context, cfg.Concurrency)
	finished := make(chan completion, cfg.Concurrency)
	next, active := 0, 0
	exclusiveActive := false
	for next < len(tests) || active > 0 {
		for next < len(tests) && active < cfg.Concurrency && !exclusiveActive && ctx.Err() == nil && !admissionClosed.Load() {
			test := tests[next]
			// Leave the exclusive workload at the head of the queue while fixtures drain.
			if test.Exclusive && active > 0 {
				break
			}
			index := next
			next++
			name := fmt.Sprintf("peira-%s-%d", runID, index+1)
			artifactDir := fmt.Sprintf("test-%d", index+1)
			testDir := filepath.Join(dir, artifactDir)
			if err := os.Mkdir(testDir, 0700); err != nil {
				record(completion{index: index, result: jobResult{err: err}}, true)
				cancel()
				break
			}
			workloads[index].ArtifactDir = artifactDir
			event := completion{index: index, namespace: name, admitted: time.Now().UnixMilli()}
			test.progress.phase("allocating")
			namespace, err := c.newNamespace(ctx, name, runID, test.Name)
			if err != nil {
				event.result.err = fmt.Errorf("create namespace %s: %w", name, err)
				record(event, true)
				cancel()
				break
			}
			print("START    %s  %s\n", test.Name, namespace.Name)
			active++
			exclusiveActive = test.Exclusive
			go func() {
				if test.progress != nil {
					logCtx, stopLogs := context.WithCancel(ctx)
					defer stopLogs()
					test.progress.watch(logCtx, namespace.Name, testDir, test)
				}
				onFailure := func(failure *liveFailure) {
					test.progress.diagnostic(failure.Test + "  " + failure.Output)
					if len(test.Driver) == 0 {
						closeAdmission()
					}
					name := failure.Test
					if failure.Package != "" {
						name = failure.Package + " " + name
					}
					output := failure.Output
					if output != "" && !strings.HasSuffix(output, "\n") {
						output += "\n"
					}
					print("LIVE FAIL %s  job=%s/%s pod=%s  %s\n%s", test.Name, namespace.Name, failure.Job, failure.Pod, name, output)
				}
				fixture := test.Fixture
				if len(test.Driver) != 0 {
					event.result = c.runCase(ctx, cfg, namespace.Name, test, testDir, onFailure)
					fixture = event.result.fixture
				} else {
					event.result = c.runTest(ctx, cfg, namespace.Name, test, testDir, onFailure)
				}
				event.collected = time.Now().UnixMilli()
				finished <- event
				cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(parent), 60*time.Second)
				event.cleanupErr = c.cleanup(cleanupCtx, namespace, fixture, testDir)
				stop()
				event.cleaned, event.finished = true, time.Now().UnixMilli()
				finished <- event
			}()
		}
		if admissionClosed.Load() {
			for ; next < len(tests); next++ {
				test := tests[next]
				test.progress.result("NOT RUN", nil, false)
				workloads[next].Status, workloads[next].Reason = "not_run", "fail-fast"
				print("NOT RUN  %s  fail-fast\n", test.Name)
			}
		}
		if active == 0 {
			break
		}
		event := <-finished
		if !event.cleaned {
			record(event, event.result.blocked)
			continue
		}
		active--
		workload := &workloads[event.index]
		workload.Finished = event.finished
		tests[event.index].progress.finished(event.cleanupErr)
		if event.cleanupErr != nil {
			addError("cleanup "+event.namespace, event.cleanupErr)
			cancel()
			continue
		}
		if tests[event.index].Exclusive {
			exclusiveActive = false
		}
		if cfg.observed != nil && ctx.Err() == nil && (workload.Status == "pass" || workload.Status == "fail") && event.completeSample() {
			cfg.observed[workload.Name] = workload.Finished - workload.Admitted
		}
	}
	for ; next < len(tests); next++ {
		record(completion{index: next, result: jobResult{err: fmt.Errorf("run ended before admission: %w", ctx.Err())}}, true)
	}
	if err := context.Cause(ctx); err != nil {
		addError("execution", err)
	}
	if debug != nil {
		if info := debug.info(); info != nil {
			report.Results.Extra["debug"] = info
		} else if len(report.Results.Errors) == 0 {
			if !debug.attach {
				addError("debug", errors.New("selected Job never produced a ready debugger"))
			} else if debug.job != "" && !slices.ContainsFunc(workloads[0].Jobs, func(job caseJobResult) bool {
				return job.Job == debug.job && job.JobUID != ""
			}) {
				addError("debug", fmt.Errorf("case did not start the selected Job %q", debug.job))
			}
		}
	}
	if debug == nil && (len(tests) == 0 || tests[0].once == nil) {
		// The scheduler can cancel its own context after an execution error.
		// Only cancellation of its parent came from the caller.
		report.Results.Extra["cancelled"] = parent.Err() == context.Canceled
	}
	report.Results.Extra["workloads"] = workloads
	report.Results.Summary = summarize(report.Results.Tests)
	report.Results.Summary.Start, report.Results.Summary.Stop = started.UnixMilli(), time.Now().UnixMilli()
	return report
}
