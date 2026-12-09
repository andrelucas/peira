# Proposal

## Why

Projects that build test binaries already know the top-level tests in those artifacts. Peira needs to carry that selection through execution and record enough identity and raw evidence for developers to replay it and independently check what ran.

## What Changes

- Accept a project-generated inventory of root names and the compiled artifact's SHA-256 for a workload.
- Select an exact top-level test for a fresh run or replay a recorded workload selection using the recorded worker image digest.
- Record planned roots, fixture and workload inputs, Kubernetes Job and Pod identities, and the worker's observed image alongside raw reports and logs.

## Capabilities

### New Capabilities

- `replayable-test-selection` covers artifact inventories, run records, and replay. Projects own inventory generation, the test command, and any checks they use to verify that the expected tests ran. Peira owns transport, Kubernetes execution, and recording provenance.

### Modified Capabilities

None.

## Impact

Adds optional Peira configuration and CLI flags and extends the CTRF report's workload metadata. Existing inline and Pod YAML workloads remain usable.
