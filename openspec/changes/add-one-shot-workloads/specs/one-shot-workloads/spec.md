# One-shot workloads

## Purpose

Let a developer or agent run a speculative command on Kubernetes and collect inspectable results with one invocation.

## ADDED Requirements

### Requirement: Execute one command without a configured workload

Peira SHALL accept a worker image and literal command arguments through `peira once`. It SHALL create one Job in a disposable namespace, wait for it, and save a CTRF report, observed identities, and available logs. It SHALL reclaim the namespace when the command finishes, times out, or is cancelled.

#### Scenario: Run an ordinary command

- **WHEN** a caller runs a command in an image without a Peira config or structured output
- **THEN** Peira records one named outcome from the observed command status and prints the path to the saved report

#### Scenario: The command fails or times out

- **WHEN** the command fails or the attempt expires
- **THEN** Peira returns a nonzero status, retains available diagnostics, and tears down the namespace

### Requirement: Stage a local workspace

Peira SHALL accept a local directory through `--workspace`, report the uploaded snapshot digest, and use a writable copy as the worker's working directory. It SHALL validate local input and complete workspace staging before the command runs.

#### Scenario: Run an untracked test remotely

- **WHEN** the selected directory contains a new, untracked test and tracked source changes
- **THEN** the worker can run the new test against those changes without caller-managed provisioning

[Workspace snapshot checks](../../../../../once_test.go)

#### Scenario: Workspace staging fails

- **WHEN** the snapshot cannot be uploaded or extracted successfully
- **THEN** the worker command does not start and Peira reports the failure and cleans up its namespace

### Requirement: Import Go test event outcomes

When `--events test2json` is supplied, Peira SHALL show the first available failing test diagnostic during execution, retain the raw output, and use the saved events to record named terminal test and subtest outcomes in CTRF.

#### Scenario: A subtest fails before the command finishes

- **WHEN** a Go test emits a failing subtest and then continues running
- **THEN** Peira shows that failure before the Job ends and records the completed named outcomes in the final report

#### Scenario: The build or event stream fails

- **WHEN** a build fails, no named tests ran, or a started test or package lacks a terminal event
- **THEN** Peira returns a nonzero status and retains available outcomes and diagnostics

[Go event parser checks](../../../../../once_test.go)
