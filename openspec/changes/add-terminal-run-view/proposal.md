# Proposal

## Why

A project maintainer should be able to hand a developer a command to run the project's tests independently. The developer wants to watch the run in a terminal. CI should be able to run the same selection unattended.

## What Changes

- Enable the terminal view with `peira run --ui`. Keep it off by default, including in a terminal.
- Show run progress and elapsed times. Let the developer read a selected worker's log while its Job runs.
- Let the caller use the supplied command as given or narrow the selection on the command line.
- Keep the existing unattended invocation, exit verdict and one CTRF report per run.
- **BREAKING** Keep each `report.json` in the default results directory. Remove temporary files from completed runs, including logs, raw reports and `evidence.tar`, when the next run starts. Leave active runs alone.
- Offer `peira clean` to perform the same cleanup without starting a run.

## Capabilities

### New Capabilities

- `terminal-run-view` — Peira owns the terminal feedback. Projects continue to supply their workloads, fixtures and assertions.

### Modified Capabilities

## Impact

Existing project configuration, driver commands and debugging workflows remain usable unchanged. External tools continue to own comparisons across runs.

This narrows the [existing handoff guarantee](../define-peira-contract/specs/kubernetes-test-execution/spec.md#scenario-hand-off-a-run-to-an-external-consumer). Consumers that need the raw files must copy them before the next run or `peira clean`. A future `peira archive` command could save a selected run as a compressed tarball on request.

The first version focuses on observation. Interactive test selection, changing fail-fast during a run and stopping individual tests can wait. The existing `--fail-fast` option still applies at launch.
