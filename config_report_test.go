package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestConfigSelection(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, `defaultGroup: smoke
concurrency: 2
timeout: 18s
tests:
- {name: health, groups: [smoke, all], labels: [http], image: image, command: [test], report: junit}
- {name: read-marker, groups: [smoke, all], priority: 10, labels: [http], image: image, command: [test], report: ctrf}
- {name: control, groups: [controls, all], image: image, command: [test], report: junit}
`)
	cfg, err := loadConfig(root)
	if err != nil || cfg.Concurrency != 2 || cfg.Timeout.String() != "18s" {
		t.Fatalf("load config: %+v, %v", cfg, err)
	}
	for _, selection := range []struct {
		group, name, label string
		want               []string
	}{
		{want: []string{"read-marker", "health"}},
		{group: "all", name: "marker", label: "http", want: []string{"read-marker"}},
		{group: "controls", want: []string{"control"}},
	} {
		tests, err := selectTests(cfg, selection.group, selection.name, selection.label)
		var names []string
		for _, test := range tests {
			names = append(names, test.Name)
		}
		if err != nil || !reflect.DeepEqual(names, selection.want) {
			t.Fatalf("selection %+v: got %v, %v", selection, names, err)
		}
	}
	if _, err := selectTests(cfg, "smoke", "missing", ""); err == nil {
		t.Fatal("accepted empty selection")
	}
	writeConfig(t, root, "concurency: 2\n")
	if _, err := loadConfig(root); err == nil || !strings.Contains(err.Error(), "concurency") {
		t.Fatalf("unknown config field: %v", err)
	}
}

func writeConfig(t *testing.T, root, contents string) {
	t.Helper()
	path := filepath.Join(root, ".peira")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "config.yaml"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestReportFormats(t *testing.T) {
	const junit = `<testsuites tests="3"><testsuite name="suite" tests="3">
<testcase name="pass" time="0.025"/><testcase name="fail"><failure message="different marker"/></testcase>
<testcase name="skip"><skipped/></testcase></testsuite></testsuites>`
	for _, sample := range []struct{ format, data string }{
		{"junit", junit},
		{"ctrf", `{"reportFormat":"CTRF","specVersion":"0.2.0","results":{"tool":{"name":"gotest"},"summary":{"tests":3,"passed":1,"failed":1,"skipped":1},"tests":[{"name":"pass","status":"passed","duration":25},{"name":"fail","status":"failed","duration":0,"message":"different marker"},{"name":"skip","status":"skipped","duration":0}]}}`},
	} {
		cases, err := readCases(sample.format, sample.data)
		if err != nil || len(cases) != 3 || cases[0].Duration == nil || *cases[0].Duration != 25 || cases[1].Message != "different marker" {
			t.Fatalf("%s: %+v, %v", sample.format, cases, err)
		}
		if want := (reportSummary{Tests: 3, Passed: 1, Failed: 1, Skipped: 1}); summarize(cases) != want {
			t.Fatalf("%s: bad summary %+v", sample.format, summarize(cases))
		}
	}
	for _, data := range []string{"", strings.Repeat(" ", reportLimit-1) + junit, `<testsuites tests="2"><testcase name="one"/></testsuites>`, `<testsuite failures="1"><testcase name="one"/></testsuite>`, junit + `<testsuite/>`} {
		if _, err := readCases("junit", data); err == nil {
			t.Fatal("accepted incomplete or invalid JUnit report")
		}
	}
}
