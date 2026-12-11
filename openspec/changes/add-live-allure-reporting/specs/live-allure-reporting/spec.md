# Live Allure reporting

## Purpose

Let developers inspect completed Kubernetes test outcomes in Allure while the rest of a Peira run executes.

## ADDED Requirements

### Requirement: Display completed workload outcomes during a run

Peira SHALL offer `peira run --allure-live` to start an Allure Report 3 watcher on loopback and publish the normalized results of each workload when collection finishes. For a multi-Job case, this milestone is the collection of the case driver's verdict. Peira SHALL publish collected assertion details and execution errors.

#### Scenario: Inspect a completed workload while another is still running

- **WHEN** Peira collects a completed workload's report while another workload is still running
- **THEN** its outcomes are available in the Allure viewer before the combined CTRF report is finalized

[Gated admission check](../../../../../kubernetes_test.go)

#### Scenario: Use a fixed port for forwarding

- **WHEN** the caller supplies `--allure-port` with a nonzero port and enables live reporting
- **THEN** the watcher serves the live report on that loopback port

#### Scenario: Allure is missing

- **WHEN** the caller requests live reporting and the Allure executable is unavailable
- **THEN** Peira reports the missing executable before creating a test namespace

### Requirement: Keep the final result available after the live session

Peira SHALL stop its watcher when the run ends and retain the exported outcomes and final Allure report alongside the combined CTRF report. On an Allure error, Peira SHALL retain the available test records and report the error separately from the test verdict.

#### Scenario: Open the saved report directly

- **WHEN** Peira successfully renders the final Allure report
- **THEN** Peira prints the absolute path to a single HTML report that opens in a browser after the watcher stops

#### Scenario: A test fails in a live reporting run

- **WHEN** a workload records a failure while Allure live reporting is enabled
- **THEN** the failure appears in the final Allure report and Peira returns the recorded failing test verdict

#### Scenario: Cancel a live reporting run

- **WHEN** the caller cancels a live reporting run
- **THEN** Peira attempts its normal cleanup, retains the available results, and shuts down the live viewer

### Requirement: Compare outcomes across runs

Peira SHALL configure Allure's history file in the parent results directory. The watcher SHALL read that history without adding an entry. Each successful final render SHALL add one history entry while preserving entries from other concurrent runs.

#### Scenario: Compare a filtered run on a different commit

- **WHEN** two Allure-enabled runs share a results directory and a later run selects only some of the earlier tests on a different commit
- **THEN** the final report has history for tests by identity across the commits
- **AND** absent tests contribute no outcome to the later run

#### Scenario: Two runs finish concurrently

- **WHEN** two runs render their final Allure reports concurrently under the same results directory
- **THEN** Allure history records both runs once

#### Scenario: Final rendering fails

- **WHEN** Allure fails during final rendering
- **THEN** earlier history entries remain available for the next run

#### Scenario: Display dates for test history

- **WHEN** a final report includes previous test outcomes
- **THEN** Allure dates new entries using the result collection time and older undated entries using the saved run timestamp
