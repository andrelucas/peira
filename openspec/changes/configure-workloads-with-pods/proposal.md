# Proposal

## Why

Projects need to supply the environment, resources, placement, and init containers for test workloads. Kubernetes Pod YAML already expresses those inputs.

## What Changes

- Allow a selected test to reference a source-relative `v1` Pod file.
- Run that Pod specification as a Peira-managed Job and collect logs, events, and reports from the intended test container.
- Verify a real Job whose test depends on the Pod's settings and init container.

## Capabilities

### New Capabilities

- `pod-workload-configuration` — Projects own the Pod specification. Peira owns Job admission, namespace isolation, evidence collection, and cleanup.

### Modified Capabilities

## Impact

Adds `pod` and optional `container` fields to workload configuration. Existing image and command entries remain valid.
