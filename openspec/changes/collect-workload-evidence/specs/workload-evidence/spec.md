# Workload evidence

## Purpose

Peira retains the test reports, event streams, and diagnostics needed to understand a run after its disposable resources have been reclaimed.

## ADDED Requirements

### Requirement: Retrieve file-based reports and evidence

For evidence-enabled workloads, Peira SHALL provide a directory for a JUnit or CTRF report and project-selected files. It SHALL retrieve the directory through the selected Kubernetes API before dismantling the workload and use the report in the final verdict.

#### Scenario: A large result survives namespace cleanup

- **GIVEN** a workload writes a report with hundreds of cases, its raw test events, and a diagnostic file
- **WHEN** the workload finishes on Kubernetes
- **THEN** Peira imports every reported case and retains the original report, events, and diagnostic file after namespace removal

### Requirement: Retain evidence after unsuccessful execution

Peira SHALL attempt evidence collection within a bounded window after a timeout, cancellation, or setup failure and before namespace cleanup. It SHALL retain available diagnostics and indicate incomplete collection or a missing final report in the run verdict.

#### Scenario: Kubernetes reports completion after collection

- **WHEN** the worker has exited, Peira collects its evidence, and Kubernetes takes longer than the remaining collection window to report a terminal Job state
- **THEN** Peira uses a fresh bounded window to release the companion and observe the Job state
- **AND** Peira retains the collected outcomes and artifacts and identifies any failure by its execution, collection, or completion phase

[Job completion phase checks](../../../../../evidence_test.go)

#### Scenario: A workload times out before the final report

- **GIVEN** a workload writes some evidence files and has yet to write its report
- **WHEN** the execution deadline expires while the Pod is available
- **THEN** Peira retains the available files and logs, reports the timeout and missing result, and reclaims the namespace

#### Scenario: Fixture setup fails before the Job starts

- **GIVEN** fixture setup has created resources in the test namespace
- **WHEN** setup fails before the workload starts
- **THEN** Peira collects available fixture logs, Pod status, and events before reclaiming the namespace and reporting the failure
