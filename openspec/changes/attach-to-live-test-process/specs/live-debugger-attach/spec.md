# Live debugger attach

## Purpose

Connect a native debugger to an already-running process while retaining the fixture and Job that produced the behavior under investigation.

## ADDED Requirements

### Requirement: Prepare a running Job for debugger attachment

Peira SHALL offer a debug mode in which the selected worker starts with its normal command and arguments. It SHALL publish an attachment descriptor when it observes the worker running and keep its fixture for the bounded debug session.

#### Scenario: Wait until the worker stalls

- **WHEN** a launched worker reaches a stall after setup in the case namespace
- **THEN** the caller can request debugger attachment without recreating its Job, Pod, or fixture

### Requirement: Attach to the caller-selected process

Peira SHALL accept a positive PID or an exact absolute executable path. It SHALL reject a missing or ambiguous executable match and allow a corrected request while the session remains active. It SHALL run the profile's debugger in the selected worker container and expose the debugger through the existing loopback tunnel and metadata contract.

#### Scenario: Attach to a child of the test harness

- **WHEN** the worker's parent process has launched a child and the caller selects the child's executable
- **THEN** the debugger attaches to that child and the ready event identifies the same Job and Pod and the resolved PID

[Live child self-test](../../../../../selftest/debug/live)

### Requirement: Retain outcomes and clean up an attached session

Peira SHALL retain debugger diagnostics separately from worker logs, keep an observed completed result, and close the tunnel and reclaim the fixture on completion or handled cancellation. A selected Job that completes without a debugger attachment SHALL retain its ordinary verdict and exit status, including when it completes before an attachment descriptor is published.

#### Scenario: Finish after inspecting a stalled process

- **WHEN** an attached caller continues the process and it finishes the test
- **THEN** Peira retains the normal outcome alongside the debugger log and reclaims the case namespace

#### Scenario: Finish without attaching a debugger

- **WHEN** the selected Job runs successfully and the caller makes no attach request
- **THEN** Peira reports the ordinary passing result, exits zero, and reclaims the case namespace
