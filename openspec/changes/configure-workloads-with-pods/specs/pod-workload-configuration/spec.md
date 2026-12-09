# Pod workload configuration

## Purpose

Projects can describe test workloads using ordinary Kubernetes Pod YAML and run them through Peira's Job lifecycle.

## ADDED Requirements

### Requirement: Load selected Pod workload definitions

A test entry SHALL accept either a source-relative `pod` file containing one `v1` Pod or inline `image` and `command` values. Peira SHALL validate selected Pod definitions before creating workload resources.

#### Scenario: Reject an invalid selected Pod file

- **GIVEN** a selected entry references a Pod file containing a different Kubernetes kind or multiple objects
- **WHEN** the caller runs the selection
- **THEN** Peira reports the invalid file before creating a namespace

#### Scenario: Filter past an unrelated Pod file

- **GIVEN** an invalid Pod file belongs only to a test outside the selection
- **WHEN** the caller runs the selected tests
- **THEN** the unrelated Pod file is never needed to run them

### Requirement: Use the supplied Pod as the Job template

Peira SHALL use the supplied Pod specification to run a Job in the test's disposable namespace. The Job SHALL honour the workload's env vars, resource and placement settings, volumes, and init containers. Peira SHALL control Job identity, deadlines, and the no-retry execution policy.

#### Scenario: A test depends on a prepared volume

- **GIVEN** a Pod template declares an init container, a shared volume, and an environment variable
- **WHEN** Peira runs the test Job
- **THEN** the test reads the init container's output and environment variable from within its assigned namespace

### Requirement: Attribute collection to the test container

Peira SHALL use the selected ordinary container for the workload's exit status, logs, live events, and report. It SHALL select the only ordinary container, select a container named `test` by default when there are several, or honour an explicit `container` selection.

#### Scenario: A named worker emits live diagnostics and a report

- **GIVEN** a Pod specifies several containers and Peira config names a worker
- **WHEN** the worker emits test events and writes its report
- **THEN** Peira collects the worker's events, evidence, and result and verifies namespace removal
