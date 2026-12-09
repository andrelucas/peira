package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const artifactHash = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
const workerDigest = "sha256:" + artifactHash

func TestInventorySelection(t *testing.T) {
	dir := t.TempDir()
	for _, item := range []struct {
		name, roots, digest, requested, wantErr string
		want                                    []string
	}{
		{name: "all", roots: `["TestZ","TestA","TestA+"]`, digest: artifactHash, want: []string{"TestZ", "TestA", "TestA+"}},
		{name: "exact", roots: `["TestA","TestA+"]`, digest: artifactHash, requested: "TestA+", want: []string{"TestA+"}},
		{name: "duplicate", roots: `["TestA","TestA"]`, digest: artifactHash, wantErr: "duplicate root"},
		{name: "unknown root", roots: `["TestAA"]`, digest: artifactHash, requested: "TestA", wantErr: "absent from the inventory"},
		{name: "subtest", roots: `["TestA/subtest"]`, digest: artifactHash, wantErr: "invalid or duplicate root"},
		{name: "bad digest", roots: `["TestA"]`, digest: "invalid", wantErr: "binarySha256"},
	} {
		t.Run(item.name, func(t *testing.T) {
			writePodFile(t, dir, "inventory.json", fmt.Sprintf(`{"roots":%s,"binarySha256":%q}`, item.roots, item.digest))
			test := testConfig{Inventory: "inventory.json", Image: "local/test:v1", Command: []string{"/check"}}
			err := test.loadSelection(dir, item.requested)
			if item.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), item.wantErr) {
					t.Fatalf("selection error = %v, want %q", err, item.wantErr)
				}
				return
			}
			if err != nil || !slices.Equal(test.selection.Roots, item.want) || test.selection.BinarySHA256 != artifactHash {
				t.Fatalf("selection = %+v, error = %v", test.selection, err)
			}
			if item.requested != "" {
				template := test.jobTemplate("example")
				for _, env := range template.Spec.Containers[0].Env {
					if env.Name == "PEIRA_TEST_RUN" {
						pattern := regexp.MustCompile(env.Value)
						if !pattern.MatchString("TestA+") || pattern.MatchString("TestAA") || pattern.MatchString("TestA++") {
							t.Fatalf("inexact Go selection: %s", pattern)
						}
						return
					}
				}
				t.Fatal("missing PEIRA_TEST_RUN")
			}
		})
	}
}

func TestReplayPreflight(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".peira"), 0700); err != nil {
		t.Fatal(err)
	}
	const image = "registry.example:5000/tests/replay:v1"
	writePodFile(t, dir, ".peira/config.yaml", `defaultGroup: other
fixtures:
  fixture: fixture.yaml
tests:
  - name: exact
    image: `+image+`
    command: [/check]
    report: junit
    fixture: fixture
    inventory: inventory.json
  - name: exact-plus
    groups: [other]
    pod: ignored.yaml
    report: ctrf
`)
	writePodFile(t, dir, "inventory.json", fmt.Sprintf(`{"roots":["TestA","TestB"],"binarySha256":%q}`, artifactHash))
	writePodFile(t, dir, "fixture.yaml", "fixture bytes")
	cfg, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	test := cfg.Tests[0]
	if err := test.loadSelection(dir, "TestA"); err != nil {
		t.Fatal(err)
	}
	test.templateHash, err = test.templateFingerprint()
	if err != nil {
		t.Fatal(err)
	}
	test.fixtureHash, err = fixtureFingerprint(cfg.Fixtures[test.Fixture])
	if err != nil {
		t.Fatal(err)
	}
	prior := workloadResult{
		Name: test.Name, Selection: &testSelection{Roots: []string{"TestA", "TestB"}, BinarySHA256: artifactHash},
		TemplateSHA256: test.templateHash, Fixture: test.Fixture, FixtureSHA256: test.fixtureHash,
		jobIdentity: jobIdentity{JobUID: "job-1", PodUID: "pod-1", ImageID: "docker-pullable://registry.example:5000/tests/replay@" + workerDigest, ImageDigest: workerDigest},
	}
	path := filepath.Join(dir, "report.json")
	writePrior := func(item workloadResult) {
		t.Helper()
		report := ctrfReport{RunID: "attempt-1", Results: reportResults{Tool: reportTool{Name: "peira"}, Extra: map[string]any{"workloads": []workloadResult{item}}}}
		if err := writeJSON(path, report); err != nil {
			t.Fatal(err)
		}
	}
	writePrior(prior)
	if err := test.loadReplay(path, "TestA"); err != nil {
		t.Fatal(err)
	}
	template := test.jobTemplate("fresh-namespace")
	if got := template.Spec.Containers[0].Image; got != "registry.example:5000/tests/replay@"+workerDigest || test.replay.runID != "attempt-1" {
		t.Fatalf("replay image = %q, plan = %+v", got, test.replay)
	}
	if err := test.loadSelection(dir, ""); err != nil {
		t.Fatal(err)
	}
	ordered := prior
	ordered.Selection = &testSelection{Roots: []string{"TestB", "TestA"}, BinarySHA256: artifactHash}
	writePrior(ordered)
	if err := test.loadReplay(path, ""); err != nil || !slices.Equal(test.selection.Roots, ordered.Selection.Roots) {
		t.Fatalf("replay should preserve the order of the recorded selection: %v, %v", test.selection, err)
	}
	// The incompatible inputs must be rejected even when the CLI has no usable kubeconfig.
	for _, item := range []struct {
		name, want string
		modify     func(*workloadResult)
	}{
		{"other root", "absent from the recorded selection", func(prior *workloadResult) { prior.Selection.Roots = []string{"TestB"} }},
		{"changed binary", "differs from the recorded inputs", func(prior *workloadResult) { prior.Selection.BinarySHA256 = strings.Repeat("0", 64) }},
		{"changed fixture", "differs from the recorded inputs", func(prior *workloadResult) { prior.FixtureSHA256 = "different" }},
		{"changed workload", "differs from the recorded inputs", func(prior *workloadResult) { prior.TemplateSHA256 = "different" }},
		{"unresolved image", "no repository digest", func(prior *workloadResult) { prior.ImageID = "containerd://" + workerDigest }},
		{"no Pod", "no verifiable worker image", func(prior *workloadResult) { prior.PodUID = "" }},
	} {
		t.Run(item.name, func(t *testing.T) {
			recorded := prior
			selection := *prior.Selection
			recorded.Selection = &selection
			item.modify(&recorded)
			writePrior(recorded)
			err := runCLI(t.Context(), []string{"run", "--workload", "exact", "--root", "TestA", "--replay", path,
				"--kubeconfig", filepath.Join(dir, "missing-kubeconfig")}, dir, io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), item.want) {
				t.Fatalf("preflight = %v, want %q", err, item.want)
			}
		})
	}
}

func TestFixtureFingerprint(t *testing.T) {
	dir := t.TempDir()
	writePodFile(t, dir, "actual.yaml", "manifest one")
	first, err := fixtureFingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "actual.yaml"), filepath.Join(dir, "renamed.yaml")); err != nil {
		t.Fatal(err)
	}
	second, err := fixtureFingerprint(dir)
	if err != nil || first == second {
		t.Fatalf("fixture rename: fingerprints = %q, %q, err = %v", first, second, err)
	}
	writePodFile(t, dir, "renamed.yaml", "manifest two")
	third, err := fixtureFingerprint(dir)
	if err != nil || second == third {
		t.Fatalf("fixture change: fingerprints = %q, %q, err = %v", second, third, err)
	}
}
