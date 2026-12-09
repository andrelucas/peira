package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
