# Replayable test selection

## Purpose

Record the selection and execution of roots from compiled test artifacts so projects can replay a failing root and qualify runs independently.

## ADDED Requirements

### Requirement: Accept a build-generated root inventory

A workload MAY name a source-relative JSON inventory with its root names and supplied test-binary SHA-256. Peira SHALL pass the exact selected roots to the configured worker. A run SHALL accept an exact workload and root to select a single root. Peira SHALL validate the selection before creating cluster resources.

#### Scenario: Run all available roots

- **WHEN** a selected workload has an inventory and the caller supplies no root override
- **THEN** the worker receives every root in that inventory in its recorded order

#### Scenario: Reject unusable selections

- **WHEN** a selected inventory contains duplicate roots, has an invalid digest, or lacks a requested root
- **THEN** Peira reports the error before creating a namespace

[Inventory validation check](../../../../../selection_test.go)

### Requirement: Retain a record for independent checking

Peira SHALL record the planned roots and supplied binary SHA-256 alongside fixture and workload input identities. It SHALL retain the attempt ID, available Job and Pod UIDs, observed worker image identity, and locations of raw outcomes. The planned selection SHALL include workloads left unrun. Projects MAY compare the raw evidence against the planned selection using their own qualification policy.

#### Scenario: A failure stops further admission

- **WHEN** fail-fast closes admission with inventoried workloads still queued
- **THEN** each queued workload remains in the report with its exact intended roots and a `not_run` status

[Scheduler check](../../../../../kubernetes_test.go)

### Requirement: Replay an exact selection on the recorded worker image

Peira SHALL support replay of the recorded roots of one workload from a prior report in a fresh attempt. The caller MAY narrow replay to one of those roots. Peira SHALL verify the current fixture, workload, and supplied binary identities and submit a digest-pinned worker image. Peira SHALL report unverifiable or different observed worker image identities as run errors.

#### Scenario: Replay a recorded root

- **WHEN** the caller names a workload and one of its recorded roots from a prior attempt with a replayable image
- **THEN** Peira runs only that root on the immutable worker image, records a new attempt ID, and links it to the prior attempt

#### Scenario: Reject stale replay inputs

- **WHEN** the requested root was absent from the recorded selection, a required input differs, or the image cannot be pinned
- **THEN** Peira rejects replay before creating a namespace

[Replay preflight check](../../../../../selection_test.go)
