# Proposal

## Why

The Pod termination message is too small for reports with hundreds of test cases. Developers also need the original events and diagnostics after Peira deletes a disposable namespace.

## What Changes

- Let workloads opt into a directory for a full JUnit or CTRF report and selected evidence files.
- Retrieve that directory using the Kubernetes API before namespace cleanup. Give collection a bounded window after the execution deadline.
- Save available Pod status, events, and container logs on unsuccessful runs with evidence enabled, including failures before a test Job starts.

## Capabilities

### New Capabilities

- `workload-evidence` — Peira owns retrieval, retained evidence, and its effect on the run verdict. Projects write reports and select the evidence files to retain.

### Modified Capabilities

## Impact

Adds the `evidence` workload option, an evidence directory environment variable, and archived files in the local run output. File collection needs access to the Kubernetes Pod exec API.
