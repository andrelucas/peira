# Workload order

## Purpose

Callers can use recent workload durations to choose the admission order independently of how a failure affects the queue.

## ADDED Requirements

### Requirement: Choose the admission order

`peira run` SHALL accept `--order longest`, `--order shortest` and `--order declared`. Without an explicit choice it SHALL use longest first unless `--fail-fast` is set, in which case it SHALL use shortest first. The order SHALL leave selection, failure policy and reporting unchanged. The terminal view SHALL list workloads in the same order as the admission queue.

#### Scenario: Select a default or override

- **GIVEN** equally prioritised workloads declared in the order medium, slow, fast with distinct duration estimates
- **WHEN** the developer runs the selection normally
- **THEN** the order is slow, medium, fast
- **AND** with `--fail-fast` the order is fast, medium, slow
- **AND** with `--fail-fast --order longest` the order is slow, medium, fast and failure still stops further admission
- **AND** with `--order declared` the order is medium, slow, fast

#### Scenario: Reject an unknown order

- **WHEN** a caller supplies an unsupported order
- **THEN** Peira explains the choices before contacting Kubernetes

Run `go test -run 'TestRunOrder|TestGatedFixtureAdmission' .` for [order options and the queue](../../../../../order_test.go) and [admission on failure](../../../../../kubernetes_test.go).

### Requirement: Preserve explicit scheduling constraints

Peira SHALL respect higher priorities first. Duration ordering SHALL apply within a priority level without moving work across an exclusive workload. Unmeasured workloads SHALL lead each such group in duration modes. Ties SHALL retain declaration order.

#### Scenario: Start with partial history

- **GIVEN** a high priority workload and several ordinary workloads including one new workload and an exclusive case
- **WHEN** a caller uses duration ordering
- **THEN** the higher priority workload leads, the new workload leads its part of the queue and the exclusive case still drains earlier work and runs alone
- **AND** without usable estimates the order is the existing priority and declaration order

Run `go test -run 'TestOrderConstraints|TestExclusiveAdmission' .` for [ordering](../../../../../order_test.go) and [exclusive cleanup](../../../../../exclusive_test.go).

### Requirement: Estimate complete slot durations

Peira SHALL learn recent durations by workload name from admission through verified cleanup, including setup and evidence collection. Cancelled, incomplete, skipped and unstarted work, debugging, one-off commands, replay and individual root selections SHALL leave estimates unchanged. History SHALL be optional and independent of the run verdict.

#### Scenario: Learn across invocations

- **WHEN** workloads complete in a checkout and the developer repeats the selection
- **THEN** the scheduler uses their observed slot durations, including for complete assertion failures
- **AND** a single unusual duration among five similar observations does not dominate the estimate

#### Scenario: Recover from interrupted or missing observations

- **WHEN** a workload is interrupted or its cleanup fails
- **THEN** it retains its previous estimate
- **AND** missing or unreadable history allows the next run to proceed

Run `go test -run 'TestDuration|TestRunOrder' .` for [learning, exclusions and recovery](../../../../../order_test.go).
