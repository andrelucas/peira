# Terminal run view

## Purpose

A developer can run a command supplied by a maintainer and watch the tests in a terminal. An unattended caller can run the same selection without the terminal view.

## ADDED Requirements

### Requirement: Run the supplied selection

Peira SHALL enable the terminal view only when the caller requests `peira run --ui`. Peira SHALL accept the existing project definitions and command-line selectors in either mode and start the selected tests without requiring interactive input.

#### Scenario: Keep ordinary terminal output by default

- **WHEN** a developer runs `peira run --group smoke` in a terminal
- **THEN** Peira prints its usual progress and summary without opening the terminal view

#### Scenario: Run the same group independently

- **GIVEN** a clean checkout with the [smoke self-test prerequisites](../../../../../README.md#self-tests) available
- **WHEN** a developer runs `peira run --ui --group smoke` and an unattended caller runs `peira run --group smoke` without a terminal
- **THEN** each invocation runs `smoke/health` and `smoke/read-marker` and exits zero on success

#### Scenario: Narrow the supplied command

- **WHEN** the developer adds `--filter read-marker` to the smoke group command with the terminal view
- **THEN** Peira runs only `smoke/read-marker` and shows its outcome

Run `go test -run TestViewCLI .` for [terminal preflight and option discovery](../../../../../view_test.go).

### Requirement: Follow concurrent workloads

The terminal view SHALL show elapsed time for the run and each active workload, retain completed durations, and distinguish queued work, fixture setup, execution and cleanup. It SHALL show the selected workload's position and display a scrollbar when the overview cannot fit the whole list.

#### Scenario: Watch a group with more workloads than slots

- **WHEN** a developer runs `peira run --ui --group parallel` with the [self-test configuration](../../../../../.peira/config.yaml)
- **THEN** the developer can see which workloads hold the two slots and which are waiting
- **AND** elapsed times advance while work is in progress, even when the workers produce no output
- **AND** a workload's duration stops advancing when its cleanup finishes

Run `go test -run 'TestRunView|TestViewFailureDuringCleanup' .` for [timings, status, input and cancellation](../../../../../view_test.go).

#### Scenario: Navigate a long workload list

- **GIVEN** the overview fits six of twelve workloads
- **WHEN** the developer presses ↑ from the first workload
- **THEN** the selection wraps to the last workload, the counter reads `12/12` and the scrollbar reaches the bottom
- **AND** each row shows its own name without leftover text or overlap with its status
- **WHEN** the developer enlarges the terminal to fit all twelve workloads
- **THEN** the scrollbar disappears and the selection stays on the same workload

Run `go test -run 'TestWorkloadScrollbar|TestWorkloadRepaint' .` for [list navigation and redraws](../../../../../view_test.go).

To try scrolling and resizing in a terminal, run `go test -tags uidemo -run TestUIDemo -timeout 0` with [83 simulated workloads](../../../../../view_demo_test.go). Press Ctrl+C to exit.

### Requirement: Read a worker log during execution

The terminal view SHALL let the developer select a workload and read available worker output while its Job is running. For a case with several Jobs the view SHALL identify which Job produced the output. The view SHALL mark the focused pane and apply ↑/↓, Page Up/Down and Home/End to that pane. The log pane SHALL show a scrollbar when there is more output than fits.

#### Scenario: Navigate one pane at a time

- **GIVEN** the workload list and the selected worker's log each span several pages
- **WHEN** the developer presses Page Down with Workloads focused
- **THEN** the selection moves one page through the workloads
- **WHEN** the developer presses Tab to focus Logs, then ↑ and Page Up
- **THEN** the log moves back one line and one page, its scrollbar moves up and the workload selection stays put
- **AND** switching focus with Tab or Shift+Tab preserves the paused log
- **AND** End in Logs resumes following the selected source

Run `go test -run 'TestViewPaneFocus|TestViewLogScrollbar|TestWorkloadScrollbar' .` for [focus and log navigation](../../../../../view_logs_test.go) and [workload navigation](../../../../../view_test.go).

#### Scenario: Inspect a worker waiting for a fixture

- **GIVEN** the [case self-test prerequisites](../../../../../README.md#self-tests) are available
- **WHEN** a developer runs `peira run --ui --workload case/continuity` and inspects the `overlap` Job
- **THEN** the developer can read the [worker's waiting message](../../../../../selftest/case_worker.go) before the Job finishes without looking up a namespace or Pod

#### Scenario: Read earlier output while a case continues

- **WHEN** the developer scrolls back in a worker log and another Job starts
- **THEN** the view keeps the selected source and earlier output visible until the developer resumes following or changes selection

#### Scenario: Recover from terminal output during a run

- **WHEN** other output scrolls the terminal while the view is active
- **THEN** the next refresh restores the log heading, log lines and a single key guide on the bottom row without a resize

Run `go test -run 'TestViewLogScroll|TestViewLiveWorker|TestViewRepaintAfterScroll' .` for [live log delivery, bounded scrollback, source selection and redraws](../../../../../view_logs_test.go).

### Requirement: Observe the same run and verdict

The terminal view SHALL show progress and the final verdict of the configured run. Enabling the view SHALL leave the run's exit status, single CTRF report and evidence collection unchanged.

#### Scenario: A worker reports failure despite exiting zero

- **WHEN** the developer runs the [failure controls](../../../../../.peira/config.yaml) with the terminal view
- **THEN** the view shows both failures and Peira exits nonzero
- **AND** the caller can inspect both failures in the same `report.json` and access the original JUnit and CTRF reports after cleanup

#### Scenario: Investigate a failure using the existing debugger

- **GIVEN** the [native debugging self-tests](../../../../../README.md#self-tests) are available
- **WHEN** a caller runs `peira debug --workload debug/rust --job worker` without the terminal view
- **THEN** Peira uses the existing case fixture and debugger profile and provides the connection address for the selected Job

### Requirement: Keep reports and expire temporary run files

In the project's default results directory, Peira SHALL keep each run's `report.json`. When a fresh run starts, with or without the terminal view, Peira SHALL remove the other temporary files it collected for completed runs. A resumed run SHALL defer this cleanup to retain available evidence. Peira SHALL leave active runs intact and SHALL NOT automatically archive runs.

#### Scenario: Inspect evidence before starting another run

- **GIVEN** the [evidence self-tests](../../../../../README.md#self-tests) have finished and their namespaces have been removed
- **AND** the caller can inspect the worker logs, raw reports and `evidence.tar` alongside the combined report
- **WHEN** the caller starts `peira run --ui --group smoke` in the same checkout
- **THEN** the earlier `report.json` remains unchanged at its original path
- **AND** the earlier logs, raw reports and evidence are gone and Peira has created no archive

#### Scenario: Start another run while a case is active

- **GIVEN** a case is still running with the terminal view open
- **WHEN** another caller starts `peira run --group smoke` in the same checkout
- **THEN** the case can continue reading and writing its own logs and evidence

### Requirement: Clean temporary files on demand

`peira clean` SHALL remove exactly the files that starting a fresh run would remove, without starting a run or contacting Kubernetes.

#### Scenario: Free disk space after inspecting a run

- **GIVEN** a completed run has logs, raw reports and `evidence.tar` in the default results directory
- **WHEN** the caller runs `peira clean`
- **THEN** those files are removed and `report.json` remains unchanged at its original path
- **AND** Peira leaves active runs, unrelated files and custom output directories untouched
- **AND** Peira creates no new run directory

Run `go test -run TestCleanResults .` for [both cleanup paths and preservation of unrelated files](../../../../../results_test.go).
