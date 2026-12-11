package main

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOnceWorkspaceSnapshot(t *testing.T) {
	source := t.TempDir()
	for name, body := range map[string]string{
		"untracked_test.go": "package probe\n", "scripts/check.sh": "exit 0\n",
		".git/config": "repo metadata", ".peira/results/old.log": "old result", "custom/old.log": "other result",
	} {
		path := filepath.Join(source, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := snapshotWorkspace(t.Context(), source, filepath.Join(source, "custom"))
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(snapshot.archive)
	file, err := os.Open(snapshot.archive)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader := tar.NewReader(file)
	files := map[string]string{}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		files[header.Name] = string(data)
		if header.Name == "scripts/check.sh" && header.Mode&0010 == 0 {
			t.Fatal("script is not executable by the workspace group")
		}
	}
	if len(files) != 2 || files["untracked_test.go"] != "package probe\n" || files["scripts/check.sh"] != "exit 0\n" {
		t.Fatalf("unexpected workspace files: %v", files)
	}
	data, err := os.ReadFile(snapshot.archive)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	if snapshot.digest != hex.EncodeToString(digest[:]) {
		t.Fatal("workspace digest differs from the archive")
	}
}

func TestOnceWorkspaceRejectsEscapingLink(t *testing.T) {
	source := t.TempDir()
	if err := os.Symlink("../external", filepath.Join(source, "link")); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	snapshot, err := snapshotWorkspace(t.Context(), source, filepath.Join(source, ".peira", "results"))
	if err == nil || !strings.Contains(err.Error(), "points outside the workspace") {
		if snapshot != nil {
			os.Remove(snapshot.archive)
		}
		t.Fatalf("expected the escaping link to be rejected, got %v", err)
	}
}

func TestOnceGoTestEvents(t *testing.T) {
	const events = `{"Action":"start","Package":"example.org/probe"}
{"Action":"run","Package":"example.org/probe","Test":"TestProbe"}
{"Action":"run","Package":"example.org/probe","Test":"TestProbe/copy"}
{"Action":"output","Package":"example.org/probe","Test":"TestProbe/copy","Output":"copy assertion failed\n"}
{"Action":"fail","Package":"example.org/probe","Test":"TestProbe/copy","Elapsed":0.005}
{"Action":"fail","Package":"example.org/probe","Test":"TestProbe"}
{"Action":"fail","Package":"example.org/probe"}
`
	cases, err := readGoTestEvents(strings.NewReader(events))
	if err != nil || len(cases) != 2 || cases[0].Name != "TestProbe/copy" || cases[0].Status != "failed" ||
		!slices.Equal(cases[0].Suite, []string{"example.org/probe"}) || cases[0].Message != "copy assertion failed" ||
		cases[0].Duration == nil || *cases[0].Duration != 5 {
		t.Fatalf("unexpected outcomes %+v, error %v", cases, err)
	}
	for _, check := range []struct {
		name, input, diagnostic string
	}{
		{name: "truncated", input: strings.TrimSuffix(events, "\n"), diagnostic: "truncated Go test event"},
		{name: "unfinished", input: events + "{\"Action\":\"start\",\"Package\":\"other\"}\n", diagnostic: "unfinished packages"},
		{name: "build failure", input: "{\"Action\":\"build-fail\",\"ImportPath\":\"pkg\"}\n", diagnostic: "Go build failed"},
		{name: "no selected tests", input: "{\"Action\":\"start\"}\n{\"Action\":\"pass\"}\n", diagnostic: "no named test outcomes"},
	} {
		t.Run(check.name, func(t *testing.T) {
			if _, err := readGoTestEvents(strings.NewReader(check.input)); err == nil || !strings.Contains(err.Error(), check.diagnostic) {
				t.Fatalf("expected %q, got %v", check.diagnostic, err)
			}
		})
	}
}
