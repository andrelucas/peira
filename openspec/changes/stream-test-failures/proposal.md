# Proposal

## Why

A developer currently waits for the entire Job to finish to see that a test failed. Reporting the first named failure during execution shortens that feedback loop and lets the developer choose whether queued work should proceed.

## What Changes

- Display the first named Go test failure from each configured workload's live logs, including the assertion output and Job and Pod identity.
- Add an opt-in fail-fast mode that stops new admissions after a failure and accounts for the unrun workloads.
- Verify early feedback from a test that stays running after a failing subtest. Continue to collect the final report and verify cleanup before publishing the run verdict.

## Capabilities

### New Capabilities

- `live-test-diagnostics` — Peira owns live failure reporting and the decision to close admission. Projects supply Go test events on container output.

### Modified Capabilities

## Impact

Adds a workload event-format option, a run flag, and diagnostic metadata in the consolidated report. Uses the Kubernetes Pod log API in the kubeconfig context selected for the run.
