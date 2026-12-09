# Live test diagnostics

## Purpose

Peira gives developers actionable test failure details while Kubernetes workloads are still running.

## ADDED Requirements

### Requirement: Report a named test failure live

For a workload configured to emit Go `test2json` events, Peira SHALL display its first named failure as soon as it observes the event. The diagnostic SHALL include the full test name, available output for that test, and the Job and Pod identity.

#### Scenario: A subtest fails while its Job is running

- **GIVEN** a Job emits a failed subtest and keeps running
- **WHEN** Peira sees the named failure event
- **THEN** Peira displays the diagnostic before the Job terminates and retains it alongside the final report

### Requirement: Stop admissions on failure when requested

With fail-fast enabled, Peira SHALL close admission after observing a named live failure or a failed workload result. Peira SHALL account for each selected workload left unrun and collect the outcomes and cleanup status of admitted workloads.

#### Scenario: A second workload frees its slot after a live failure

- **GIVEN** a failing workload is still running, another workload finishes, and work is queued with fail-fast enabled
- **WHEN** Peira observes the failure before the slot frees
- **THEN** Peira leaves the queued workloads unrun and lets the already-admitted workload finish

#### Scenario: Continue admission by default

- **GIVEN** the same workload mix and a selected run without fail-fast
- **WHEN** a live failure is observed and another workload releases its namespace
- **THEN** Peira admits the next selected workload

### Requirement: Resolve the final verdict from retained evidence

Peira SHALL keep the live diagnostic distinct from the final workload outcome. Peira SHALL finish report collection and cleanup before emitting a final run verdict. A passing final report following a named live failure SHALL prevent a passing run.

#### Scenario: The final report omits a live failure

- **GIVEN** Peira observed a named failure during the workload
- **WHEN** the workload exits zero and supplies a passing report
- **THEN** Peira retains both observations, reports the disagreement, and exits nonzero
