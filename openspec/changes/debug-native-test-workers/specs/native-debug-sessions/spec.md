# Native debugger sessions

## Purpose

Run a selected Kubernetes test under a project-supplied debugger while keeping fixture state and results available to human and automated callers.

## ADDED Requirements

### Requirement: Launch an exact worker under its configured debugger

Peira SHALL select one configured workload for debugging and SHALL allow a multi-Job case to select one named Job from that case. It SHALL run the debugger command in the selected worker container, preserving fixture ownership and the other worker settings.

#### Scenario: Debug a later Job in a case

- **WHEN** a case submits a setup Job and then submits the named debug target
- **THEN** only the target launches under the debugger and both Jobs use the same case fixture

### Requirement: Publish a reachable debugger endpoint and identity

Peira SHALL wait for the configured debugger readiness signal, forward a loopback port to the owned Pod, and return connection details, protocol, Job and Pod UIDs, and the artifact directory. It SHALL expose the same information as a machine-readable event and a retained artifact.

#### Scenario: Attach to a native test

- **WHEN** a C++ or Rust worker launches stopped under LLDB
- **THEN** a client can connect to the reported endpoint, hit a source breakpoint, inspect a local variable, and continue the test

[C++ and Rust self-tests](../../../../../selftest/debug)

### Requirement: Bound the session and retain results

Peira SHALL give startup and the ready debug session separate time limits. It SHALL retain the normal structured report when the test completes and available artifacts when execution is interrupted. It SHALL close the forwarded port and apply ordinary Job and fixture cleanup when the session ends.

#### Scenario: Stop while the test is paused

- **WHEN** the caller interrupts a debug session before the worker finishes
- **THEN** Peira records interruption, retains available diagnostics and debugger identity, and verifies removal of the owned namespace
