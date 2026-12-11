package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyAllureHistoryUsesRunDateForUndatedTests(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "history.jsonl")
	const olderRun = `{"timestamp":1796927177279,"testResults":{"undated":{"status":"passed"},"dated":{"status":"failed","start":1796927162000,"stop":1796927163000}}}` + "\n"
	if err := os.WriteFile(source, []byte(olderRun), 0600); err != nil {
		t.Fatal(err)
	}
	staged, err := os.Create(filepath.Join(dir, "staged.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Close()
	size, err := copyAllureHistory(staged, source)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(staged.Name())
	if err != nil || int64(len(data)) != size {
		t.Fatalf("invalid staged history size %d, want %d, error %v", len(data), size, err)
	}
	var run struct {
		Timestamp   int64 `json:"timestamp"`
		TestResults map[string]struct {
			Start  int64  `json:"start"`
			Stop   int64  `json:"stop"`
			Status string `json:"status"`
		} `json:"testResults"`
	}
	if err := json.Unmarshal(data, &run); err != nil {
		t.Fatal(err)
	}
	if test := run.TestResults["undated"]; test.Stop != run.Timestamp || test.Start != 0 || test.Status != "passed" {
		t.Fatalf("undated result: %+v", test)
	}
	if test := run.TestResults["dated"]; test.Start != 1796927162000 || test.Stop != 1796927163000 || test.Status != "failed" {
		t.Fatalf("dated result changed: %+v", test)
	}
}
