# Proposal

## Why

Stopping a large selection can discard hours of completed work. A caller needs to distinguish a cancellation from a failed test and finish the selection without erasing earlier failures.

## What Changes

- Give an interrupted `peira run` a cancellation marker and exit 130 after cleanup.
- Accept `peira run --resume REPORT` to run unfinished workloads and carry earlier outcomes and evidence into one fresh report.
- Let callers resume work left by fail-fast, retry just the failures on a new build, or retry failures first while finishing the original selection.

## Capabilities

### New Capabilities

- `run-resumption` covers cancellation, recovery and provenance for configured runs.

### Modified Capabilities

None.

## Impact

Peira owns the CLI and CTRF extensions. Test definitions, case drivers and external report consumers retain their existing responsibilities.
