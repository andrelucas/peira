# Proposal

## Why

A test may stall after it has built up state in a shared fixture. Let callers attach a native debugger to the existing worker process, including a child launched by a test harness.

## What Changes

- Arm a selected Job for live attachment while it runs its normal command.
- Accept a caller's attach request by executable path or PID and start the configured debugger in the same worker container.
- Retain the Job, Pod, process, connection, and existing artifact identities through cleanup.

## Capabilities

### New Capabilities

- `live-debugger-attach` covers the caller interface and process selection for native attachment to an active Peira Job.

### Modified Capabilities

None.

## Impact

Peira owns lifecycle and transport. Worker images supply the native debugger. Projects can declare a container capability needed for debug attachment where cluster policy permits it.
