# Proposal

## Why

Developers need to inspect completed outcomes while a long Kubernetes test run is still executing and compare outcomes across runs. Allure Report 3 already serves a live report from a directory of result files and renders trends from a history file.

## What Changes

- Add `peira run --allure-live` to launch Allure Report 3 and publish completed workload outcomes during the run.
- Keep the exported results and a final Allure report alongside the CTRF report.
- Use the same Allure history for runs that share a results directory.

## Capabilities

### New Capabilities

- `live-allure-reporting`: Peira publishes structured outcomes and manages the lifetime of the local Allure watcher. Allure owns serving and rendering the report.

### Modified Capabilities

## Impact

The opt-in flag uses the `allure` executable on the caller's `PATH`. The run directory contains `allure-results/` and `allure-report/` when enabled.
