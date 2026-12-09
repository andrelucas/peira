# Proposal

## Why

Sirocco needs a practical way to run tests on Kubernetes, and the same tool should work for other projects. Recording Peira’s public contracts during direct development will give a future independent builder a starting point.

## What Changes

- Run project tests with one command using source-tree configuration and kubeconfig.
- Deploy selected fixtures from Kubernetes YAML through kapp. Support groups, filters, priority, and bounded test concurrency.
- Collect JUnit XML and CTRF results in one run report. Publish the verdict through the CLI and its exit status.
- Exercise the contract with Peira’s own small HTTP fixture and both report formats.

## Capabilities

### New Capabilities

- `kubernetes-test-execution` — Peira owns the common test execution interface. Each project supplies its own workload and assertions.

### Modified Capabilities

## Impact

The contract will govern what test authors supply, what Kubernetes environment operators provide, and what a caller can observe from a run. Sirocco is an intended consumer of the public interface.
