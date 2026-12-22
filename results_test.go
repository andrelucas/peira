package main

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestCleanResults(t *testing.T) {
	for _, command := range []string{"clean", "run"} {
		t.Run(command, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("KUBECONFIG", filepath.Join(root, "missing"))
			clean := func() {
				t.Helper()
				if err := runCLI(t.Context(), []string{"clean"}, root, io.Discard, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			clean()
			results := filepath.Join(root, ".peira", "results")
			if _, err := os.Stat(results); !os.IsNotExist(err) {
				t.Fatal("clean created results")
			}
			makeFile := func(dir, name string) string {
				t.Helper()
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				return path
			}
			start := func(output string) runOutput {
				t.Helper()
				flags := flag.NewFlagSet("test", flag.ContinueOnError)
				path := flags.String("output", results, "")
				if output != "" {
					if err := flags.Set("output", output); err != nil {
						t.Fatal(err)
					}
				}
				run, err := startRun(*path, flags)
				if err != nil {
					t.Fatal(err)
				}
				return run
			}
			active := start("")
			activeLog := makeFile(active.dir, "test-1/test.log")
			custom := start(results)
			customLog := makeFile(custom.dir, "test-1/test.log")
			if err := custom.writeReport(ctrfReport{}); err != nil {
				t.Fatal(err)
			}
			legacy := makeFile(results, "run-123/test-1/test.log")
			run := start("")
			log := makeFile(run.dir, "test-1/jobs/a/a.log")
			archive := makeFile(run.dir, "test-2/evidence.tar")
			raw := makeFile(run.dir, "test-2/test.xml")
			if err := run.writeReport(ctrfReport{RunID: "old"}); err != nil {
				t.Fatal(err)
			}
			reportPath := filepath.Join(run.dir, "report.json")
			report, err := os.ReadFile(reportPath)
			if err != nil {
				t.Fatal(err)
			}
			note := makeFile(run.dir, "test-2/notes")
			sibling := makeFile(run.dir, "notes")
			if command == "clean" {
				clean()
			} else {
				start("")
			}
			for _, path := range []string{log, archive, raw, filepath.Join(run.dir, "test-1")} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Errorf("expected %s to be gone, got %v", path, err)
				}
			}
			clean()
			for _, path := range []string{note, sibling, activeLog, customLog, legacy} {
				if got, err := os.ReadFile(path); err != nil || string(got) != "keep" {
					t.Errorf("changed %s: %q %v", path, got, err)
				}
			}
			if got, err := os.ReadFile(reportPath); err != nil || string(got) != string(report) {
				t.Errorf("report changed: %q %v", got, err)
			}
		})
	}
}
