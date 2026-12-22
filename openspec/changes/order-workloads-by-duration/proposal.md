# Proposal

## Why

A slow workload admitted late can leave most slots idle at the end of a run. When stopping on failure, checking more short workloads early can get feedback to the developer sooner.

## What Changes

- Let `peira run` schedule workloads using recent observations of how long each occupied a slot.
- Default to longest first, or shortest first with `--fail-fast`. Let callers choose either order or retain declaration order independently of failure policy.
- Keep priorities, exclusive admission, selection, and the existing reporting interface.

## Capabilities

### New Capabilities

- `workload-order` covers Peira's admission order and local timing estimates.

### Modified Capabilities

None.

## Impact

Peira owns the run flag, local estimates and queue shared by the CLI and terminal view. Projects keep their existing definitions, tests and evidence consumers.
