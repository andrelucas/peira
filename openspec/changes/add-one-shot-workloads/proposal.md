# Proposal

## Why

Developers and agents need to run exploratory checks on a cluster while their source and tests are still changing. Preparing manifests, packaging that source and converting command output makes a one-off run costly.

## What Changes

- Add `peira once` to run one image and command under Peira's usual namespace and Job lifecycle without project configuration.
- Optionally snapshot a local directory, including untracked test files, and stage it as the command's writable working directory.
- Save a CTRF report and logs for a plain command or derive named outcomes and live failures from Go test events.

## Capabilities

### New Capabilities

- `one-shot-workloads`: Peira runs, observes and cleans up a one-off command and optional workspace in a disposable namespace.

### Modified Capabilities

## Impact

The command uses the existing kubeconfig and a worker image available to the cluster. Workspace upload and Go evidence collection use permission to exec into Pods in the disposable namespace.
