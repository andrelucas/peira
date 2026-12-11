package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type onceWorkload struct {
	workspace *workspaceSnapshot
}

func runOnceCLI(ctx context.Context, args []string, root string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("peira once", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var test testConfig
	flags.StringVar(&test.Image, "image", "", "worker image (required)")
	flags.StringVar(&test.Name, "name", "", "workload name (defaults to the command name)")
	flags.StringVar(&test.Events, "events", "", "structured stdout format: test2json")
	workspace := flags.String("workspace", "", "local directory to upload as the working directory")
	timeout := flags.Duration("timeout", 10*time.Minute, "maximum time to start and run the workload")
	kubeconfig := flags.String("kubeconfig", "", "path to a kubeconfig file")
	contextName := flags.String("context", "", "kubeconfig context")
	output := flags.String("output", filepath.Join(root, ".peira", "results"), "parent directory for run reports")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: peira once --image IMAGE [options] -- COMMAND [ARG...]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	test.Command = flags.Args()
	if strings.TrimSpace(test.Image) == "" || len(test.Command) == 0 || test.Command[0] == "" {
		return errors.New("peira once requires --image and a command")
	}
	if *timeout <= 0 || test.Events != "" && test.Events != "test2json" {
		return errors.New("peira once requires a positive --timeout and supports test2json for --events")
	}
	if test.Name == "" {
		test.Name = path.Base(test.Command[0])
	}
	if strings.TrimSpace(test.Name) == "" {
		return errors.New("peira once requires a nonblank workload name")
	}
	test.once = &onceWorkload{}
	test.Evidence = test.Events == "test2json"
	api, err := openCluster(*kubeconfig, *contextName)
	if err != nil {
		return fmt.Errorf("load Kubernetes context: %w", err)
	}
	if *workspace != "" {
		snapshot, err := snapshotWorkspace(ctx, *workspace, *output)
		if err != nil {
			return fmt.Errorf("snapshot workspace: %w", err)
		}
		defer os.Remove(snapshot.archive)
		test.once.workspace = snapshot
	}
	if err := os.MkdirAll(*output, 0700); err != nil {
		return err
	}
	runDir, err := os.MkdirTemp(*output, "run-")
	if err != nil {
		return err
	}
	cfg := config{root: *workspace, Concurrency: 1, Timeout: *timeout}
	report := api.run(ctx, cfg, []testConfig{test}, runDir, stdout, false)
	reportFile := filepath.Join(runDir, "report.json")
	if err := writeJSON(reportFile, report); err != nil {
		return fmt.Errorf("write combined CTRF report: %w", err)
	}
	summary := report.Results.Summary
	failed := summary.Failed != 0 || len(report.Results.Errors) != 0
	verdict := "passed"
	if failed {
		verdict = "failed"
	}
	fmt.Fprintf(stdout, "Run %s · %d passed, %d failed, %d skipped, %d run errors\nReport: %s\n",
		verdict, summary.Passed, summary.Failed, summary.Skipped, len(report.Results.Errors), reportFile)
	if log := savedArtifact(runDir, "test-1", "test.log"); log != "" {
		fmt.Fprintf(stdout, "Log: %s\n", filepath.Join(runDir, log))
	}
	if evidence := savedArtifact(runDir, "test-1", "evidence.tar"); evidence != "" {
		fmt.Fprintf(stdout, "Evidence: %s\n", filepath.Join(runDir, evidence))
	}
	if failed {
		return errors.New("Peira run failed")
	}
	return nil
}

func savedArtifact(dir, artifactDir, name string) string {
	relative := filepath.Join(artifactDir, name)
	if info, err := os.Stat(filepath.Join(dir, relative)); err == nil && info.Mode().IsRegular() {
		return relative
	}
	return ""
}
