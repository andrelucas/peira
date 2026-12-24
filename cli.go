package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime/debug"
	"strings"
)

const rootHelp = `Peira runs tests on Kubernetes and saves CTRF results, logs, and evidence.

Usage: peira <command> [options]

Commands
  run      Run tests configured in .peira/config.yaml
  clean    Remove temporary files from completed runs, keeping reports
  once     Run one command in a disposable Kubernetes Job
  debug    Run a workload with a debugger or attach to a running worker
  job      Start and await Jobs from a case driver
  version  Show the version of this executable (also --version)
  help     Show help for a command

Examples
  peira run --group smoke
  peira once --image busybox:1.37.0 -- echo hello

Use 'peira <command> -h' for command options.
`

const runHelp = `Usage: peira run [options]

Run a selection from .peira/config.yaml in the source tree. Peira uses the
current kubeconfig context unless you pass --context.

Examples
  peira run --group smoke
  peira run --resume .peira/results/run-123/report.json
  peira run --retry-failed .peira/results/run-123/report.json
  peira run --resume .peira/results/run-123/report.json --retry-failed
  peira run --workload smoke/health`

const debugHelp = `Usage: peira debug --workload NAME [options]
       peira debug attach --session PATH (--process PATH | --pid PID)

Run one configured workload with a debugger. Use --attach to run normally and
allow an optional attachment later. See 'peira debug attach -h' for that command.

Example
  peira debug --workload debug/cpp --debugger lldb`

const onceHelp = `Usage: peira once --image IMAGE [options] -- COMMAND [ARG...]

Run one command in a temporary namespace. With --workspace, Peira uploads the
directory and uses it as the command's working directory.

Examples
  peira once --image busybox:1.37.0 -- echo hello
  peira once --image golang:1.25 --workspace . --events test2json -- go test -json ./...`

const attachHelp = `Usage: peira debug attach --session PATH (--process PATH | --pid PID)

Attach to a worker started with 'peira debug --attach'. Use the session path
printed by the running debug command.`

const jobHelp = `Usage: peira job <start|await> [options]

Run Jobs in the active case driver's namespace.

Commands
  start  Submit a Job or Pod manifest from stdin and return its UID
  await  Wait for a Job by name and UID and return its result

Use 'peira job start -h' or 'peira job await -h' for details.
`

const jobStartHelp = `Usage: peira job start [options] < manifest.yaml

Submit one Job or Pod and return its name and UID as JSON.`

const jobAwaitHelp = `Usage: peira job await NAME UID

Wait for a Job in the active case and return its result as JSON. Use the name
and UID returned by 'peira job start'.
`

const versionHelp = `Usage: peira version
       peira --version

Show the version of this executable and its source revision when available.
`

func isHelp(arg string) bool {
	return arg == "-h" || arg == "--help" || arg == "-help"
}

func parseCLIFlags(flags *flag.FlagSet, args []string, stdout io.Writer, help string) error {
	// FlagSet prints usage before returning ErrHelp. Handle it here so explicit
	// help goes to stdout and the caller can print argument errors once.
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, help+"\n\nOptions")
		flags.SetOutput(stdout)
		flags.PrintDefaults()
		return err
	}
	if err != nil {
		return fmt.Errorf("%w. Run '%s -h' for options", err, flags.Name())
	}
	return nil
}

func formatVersion(info *debug.BuildInfo) string {
	version := "(devel)"
	var revision string
	modified := false
	if info != nil {
		if info.Main.Version != "" {
			version = info.Main.Version
		}
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value[:min(len(setting.Value), 12)]
			case "vcs.modified":
				modified = setting.Value == "true"
			}
		}
	}
	var details []string
	if revision != "" {
		details = append(details, "commit "+revision)
	}
	if modified {
		details = append(details, "modified checkout")
	}
	if len(details) != 0 {
		version += " (" + strings.Join(details, ", ") + ")"
	}
	return "peira " + version
}
