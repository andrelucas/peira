package main

import (
	"bytes"
	"io"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

func TestCLIHelpOutsideProject(t *testing.T) {
	root := t.TempDir()
	t.Setenv("KUBECONFIG", filepath.Join(root, "missing-kubeconfig"))
	t.Setenv("PEIRA_CASE_SOCKET", "")
	for _, test := range []struct {
		args []string
		want []string
	}{
		{nil, []string{"Commands", "Examples"}},
		{[]string{"-h"}, []string{".peira/config.yaml", "peira once", "--version"}},
		{[]string{"--help"}, []string{"Examples", "peira run --group smoke"}},
		{[]string{"help", "run"}, []string{"Usage: peira run", "current kubeconfig context", "-fail-fast"}},
		{[]string{"once", "-h"}, []string{"Usage: peira once", "-- COMMAND", "-workspace"}},
		{[]string{"debug", "-h"}, []string{"Usage: peira debug", "peira debug attach -h"}},
		{[]string{"help", "debug", "attach"}, []string{"Usage: peira debug attach", "-session"}},
		{[]string{"job", "-h"}, []string{"Usage: peira job", "case driver"}},
		{[]string{"job", "start", "-h"}, []string{"Usage: peira job start", "-report"}},
		{[]string{"help", "job", "await"}, []string{"Usage: peira job await", "NAME UID"}},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if err := runCLI(t.Context(), test.args, root, &stdout, &stderr); err != nil || stderr.Len() != 0 {
				t.Fatalf("help returned %v, stderr %q", err, stderr.String())
			}
			for _, want := range test.want {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("help is missing %q:\n%s", want, stdout.String())
				}
			}
		})
	}
}

func TestCLIVersion(t *testing.T) {
	root := t.TempDir()
	var command, flag bytes.Buffer
	if err := runCLI(t.Context(), []string{"version"}, root, &command, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := runCLI(t.Context(), []string{"--version"}, root, &flag, io.Discard); err != nil {
		t.Fatal(err)
	}
	if command.String() != flag.String() || !strings.HasPrefix(command.String(), "peira ") {
		t.Fatalf("version = %q, --version = %q", command.String(), flag.String())
	}
}

func TestFormatVersion(t *testing.T) {
	if got := formatVersion(nil); got != "peira (devel)" {
		t.Fatalf("version without build metadata = %q", got)
	}
	installed := &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261211091653-be4de1c3de17"}}
	if got := formatVersion(installed); got != "peira v0.0.0-20261211091653-be4de1c3de17" {
		t.Fatalf("installed module version = %q", got)
	}
	checkout := &debug.BuildInfo{Settings: []debug.BuildSetting{
		{Key: "vcs.revision", Value: "be4de1c3de17dc0cc3b3425db7e1cf58b793db99"},
		{Key: "vcs.modified", Value: "true"},
	}}
	if got := formatVersion(checkout); got != "peira (devel) (commit be4de1c3de17, modified checkout)" {
		t.Fatalf("modified checkout version = %q", got)
	}
}
