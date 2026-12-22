# Design

## Context

Peira owns the run from selection through namespace reclamation. Several workloads can be active, and a driver can start several Jobs. A worker may be waiting for a fixture while its log is the best available indication of progress.

## Goals / Non-Goals

Keep progress useful while the operator reads another workload's output. Leave execution decisions with the existing scheduler and driver. See [proposal](proposal.md) for scope.

## Decisions

- `peira run --ui` uses the same CLI selectors and Kubernetes clients as ordinary execution. Feed lifecycle changes directly to a terminal view. Parsing console output would lose the distinction between a test result and completed cleanup.
- Use tcell v2.9 for key events, resizing and terminal restoration. Require terminal input and output for `--ui`. Keep the selected source and scroll position independent of other concurrent activity. Return to normal output for the verdict and report path.
- Read available logs through Kubernetes Pod logs in the workload's own namespace and the local files from kapp and the driver. The viewer uses client-go v0.35 with its own rate limiter and the run's kubeconfig, and keeps a 128 KiB tail per source. Log viewing is best effort and separate from required evidence collection.
- Publish cleanup eligibility only after a default run has finished writing its results. Use the same local operation at startup and for `peira clean`. A directory name alone cannot establish ownership or completion.

## Risks / Trade-offs

- Concurrent runs or unrelated files could lose data → limit cleanup to Peira's completed temporary artifacts. Keep older unmarked runs and caller-specified output directories intact.
- A missing log stream or a slow terminal could hold up execution → isolate rendering and bound observation to the lifetime of the workload.

## Migration Plan

Existing Go 1.25 projects need no configuration changes. Consumers needing raw evidence across runs can use `--output` or copy a finished directory before cleanup. The combined CTRF 0.3.0 report remains at its original path.
