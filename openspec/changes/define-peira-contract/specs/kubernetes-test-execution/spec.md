# Kubernetes test execution

## Purpose

Peira lets different projects run their own tests on Kubernetes through a common interface.

## ADDED Requirements

### Requirement: Subscription-free execution

Peira SHALL let a user run a test on Kubernetes and obtain its outcome without a subscription.

#### Scenario: Run without a subscription

- **GIVEN** a supported Kubernetes environment, a valid test definition, and a caller with no subscription
- **WHEN** the caller runs the test through Peira
- **THEN** Peira runs the test and reports its outcome

### Requirement: Project-neutral test inputs

Peira SHALL use a common public interface to run project-supplied tests on Kubernetes.

#### Scenario: Project-supplied test workload

- **GIVEN** a source tree declares a test image, command, and expected result format
- **WHEN** the caller runs the configured test
- **THEN** Peira runs the supplied workload and reports its outcome

### Requirement: One-command execution

Peira SHALL discover its configuration at a standard location in the source tree. Peira SHALL use kubeconfig for Kubernetes access and use the same selected context for fixture and test operations.

#### Scenario: Run from the source root

- **GIVEN** the source tree contains standard Peira configuration and the caller has a usable kubeconfig context
- **WHEN** the caller invokes the run command from the source root
- **THEN** Peira executes the configured selection and reports the verdict in that invocation

### Requirement: Discover commands and identify the executable

Peira SHALL show available commands and examples with top-level help, and show usage and options for individual commands. Peira SHALL report the running binary's version through `peira version` and `peira --version`.

#### Scenario: Ask for help or version outside a source tree

- **WHEN** a caller requests help or version information without a Peira configuration or usable kubeconfig
- **THEN** Peira prints the requested information and exits successfully

[CLI discovery checks](../../../../../cli_test.go)

### Requirement: Declarative fixtures

Peira SHALL assign each selected test a uniquely named disposable namespace, manage its fixture manifests with kapp, wait for readiness before starting the test workload, and reclaim its resources after collecting available evidence. The namespace SHALL carry the configured workload or case name in a `peira.dev/test` label value adapted to Kubernetes label rules and the exact name in a `peira.dev/test` annotation.

#### Scenario: Independent fixture instances

- **GIVEN** two concurrent tests use the same fixture resource names and Service ports
- **WHEN** one test finishes and cleans up its resources
- **THEN** the other test can still use its own fixture in its own namespace

#### Scenario: Fixture setup fails

- **WHEN** a fixture fails to become ready within the run’s deadline
- **THEN** Peira accounts for blocked tests, records the setup failure, and attempts bounded cleanup

### Requirement: Selection and bounded concurrency

Peira SHALL select tests by group and narrow the selection by name or label before provisioning fixtures. It SHALL admit higher-priority tests first and count each admitted test towards the run’s concurrency limit until its namespace is reclaimed.

#### Scenario: Narrow a group

- **GIVEN** a group has two tests that require different fixtures
- **WHEN** the caller filters the group to one test
- **THEN** Peira provisions only the selected test’s fixture and runs only that test

#### Scenario: Admit tests as slots become available

- **GIVEN** four eligible tests, a concurrency limit of two, and higher priority on the last-listed test
- **WHEN** the run starts and one of the first two admitted tests finishes and releases its namespace
- **THEN** Peira admits the high-priority test in the first pair and admits one more test when the slot opens

### Requirement: Exclusive workloads within a run

Peira SHALL accept the optional workload setting `exclusive`, defaulting to false, for both ordinary workloads and driver cases. When an exclusive workload reaches the front of the priority queue, Peira SHALL wait for every active workload's verified cleanup and run the exclusive workload alone through setup, execution, evidence collection, and verified cleanup. Exclusivity SHALL apply within the current invocation.

#### Scenario: Drain and resume concurrent workloads

- **GIVEN** two regular workloads precede an exclusive workload and two more follow it in priority order
- **WHEN** Peira runs the selection with a concurrency limit of two
- **THEN** the first pair can run concurrently, the exclusive workload starts only after both namespaces are verified reclaimed, and the last pair can run concurrently after exclusive cleanup
- **AND** Peira records the full selection and outcomes in one normal run report and marks the exclusive workload

#### Scenario: Admission stops at the exclusive workload

- **WHEN** cancellation, fail-fast, or a cleanup error stops admission while draining or while an exclusive workload is active
- **THEN** Peira leaves the remaining workloads unstarted, reports their outcomes and any run errors, and attempts bounded cleanup of admitted workloads

Run `go test -run TestExclusiveAdmission .` to exercise [gated admission and cleanup](../../../../../exclusive_test.go).

### Requirement: Consolidated report and reliable verdict

Peira SHALL accept JUnit XML and CTRF reports, show outcomes as test workloads finish, and export a consolidated CTRF report for each invocation with the available run, workload, Job, Pod, image, timing, and selection information. A zero exit status SHALL mean the selected run is complete with zero failures, including fixture, collection, and cleanup failures.

#### Scenario: Combine both report formats

- **GIVEN** concurrent test workloads produce valid JUnit XML and CTRF reports
- **WHEN** both workloads finish
- **THEN** the consolidated report includes the cases and durations from both inputs

#### Scenario: Test reports failure with exit zero

- **WHEN** a workload exits zero and supplies a report containing a failed test case
- **THEN** Peira reports the test failure and exits nonzero

#### Scenario: Required results are missing

- **WHEN** a selected workload has no complete report or cleanup cannot be verified
- **THEN** Peira records the run error and exits nonzero

#### Scenario: Hand off a run to an external consumer

- **WHEN** the caller runs Peira with an output directory that contains results from other invocations
- **THEN** Peira writes the current run's report and artifacts in a fresh run directory
- **AND** the report identifies the run and observed workloads for downstream tools
- **AND** the earlier results remain intact
