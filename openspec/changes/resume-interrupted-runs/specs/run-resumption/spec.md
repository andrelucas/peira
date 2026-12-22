# Run resumption

## Purpose

Developers and unattended callers can finish a cancelled selection without repeating completed work or hiding failures.

## ADDED Requirements

### Requirement: Identify a cancelled run

After caller cancellation Peira SHALL attempt normal cleanup, write the available results with `results.extra.cancelled` set to true, print the report path and exit 130. Execution errors, ordinary failures and timeouts alone SHALL NOT be reported as caller cancellation.

#### Scenario: Interrupt with work queued

- **WHEN** a caller interrupts a run from the terminal view or by signal
- **THEN** Peira stops admitting work and records completed, interrupted and unstarted workloads in the report
- **AND** the caller can identify cancellation independently of any recorded test failure

Run `go test -run 'TestRunCancellation|TestRunViewCancel|TestExclusiveAdmission' .` for [cancellation](../../../../../resume_test.go), [terminal input](../../../../../view_test.go) and [cleanup](../../../../../exclusive_test.go).

### Requirement: Resume the recorded selection

`peira run --resume REPORT` SHALL check the original selection and declared inputs before starting work. It SHALL retain complete results, including failures, and run interrupted and unstarted workloads from scratch under ordinary scheduling rules. It SHALL reject conflicting selectors or incompatible recorded inputs before allocation.

#### Scenario: Finish a mixed run

- **GIVEN** one pass, one completed failure, one interrupted workload and one queued workload
- **WHEN** a developer resumes with `--fail-fast`
- **THEN** only the interrupted and queued workloads start
- **AND** the earlier failure still causes a nonzero exit even if all new work passes

#### Scenario: Interrupt after a live assertion failure

- **WHEN** a worker reports a named failure and the caller interrupts the workload before its final result
- **THEN** resuming restarts the incomplete workload and keeps the observed failure in the verdict

#### Scenario: Change an input

- **WHEN** a selected workload is missing or its template, worker image reference, fixture inputs or selected binary differs
- **THEN** Peira identifies the mismatch without creating namespaces or removing earlier evidence

### Requirement: Preserve the source of results

Each resumed attempt SHALL write one consolidated report with a new run ID, `results.extra.resumedFrom` and the original `originRunId` on carried workload records. Peira SHALL preserve original test and worker identities, keep available evidence accessible and count each final outcome once.

#### Scenario: Interrupt again

- **WHEN** a caller resumes a previously resumed attempt
- **THEN** completed outcomes remain attributable to the attempts that produced them
- **AND** partial results from a restarted workload are replaced by its new outcomes

#### Scenario: Carry available files

- **WHEN** a caller resumes into a separate output directory and later cleans the original attempt
- **THEN** the retained files are still available relative to the new report
- **AND** an artifact directory that had already expired at resume time is omitted

Run `go test -run TestResume .` for [selection, compatibility, outcomes and evidence](../../../../../resume_test.go).
