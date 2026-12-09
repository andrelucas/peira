# Case-scoped fixtures

## Purpose

Let a project test coordinate several named Kubernetes Jobs against one live fixture and retain enough evidence to explain the case after cleanup.

## ADDED Requirements

### Requirement: Keep one fixture alive for the case

Peira SHALL provision one disposable namespace per admitted case, deploy its kapp fixture once, and allow Jobs to start after fixture readiness. Peira SHALL keep the fixture available between Jobs and through their results being returned to the case. An admitted case SHALL occupy one concurrency slot until namespace reclamation has been checked.

#### Scenario: Render application config with the assigned namespace

- **WHEN** a case uses a caller-provided fixture renderer
- **THEN** Peira supplies the final case namespace before deployment, so the renderer can embed an address such as `case-fixture.<namespace>:8080` in the application configuration
- **AND** Peira supplies the rendered manifests to kapp and waits for readiness before admitting Jobs

#### Scenario: Fixture rendering fails

- **WHEN** the renderer fails after Peira has allocated the namespace
- **THEN** Peira reports the setup failure, discards any partial render output, and attempts namespace cleanup

#### Scenario: Replace a fixture Pod between two Jobs

- **WHEN** the case awaits `seed`, reads its output, replaces its own fixture Pod, and starts `read` with the original handle
- **THEN** both Jobs run in the same namespace against the same fixture deployment and the case can check that the fixture Pod UID changed, the PVC UID stayed the same, and the original handle can still be used to read

[Peira PVC continuity self-test](../../../../../selftest/case/main.go)

#### Scenario: Run isolated cases concurrently

- **WHEN** two admitted cases use the same fixture and Job names
- **THEN** each case has its own namespace, Jobs, and artifacts, and mutating or cleaning up one fixture leaves the other case's fixture available

### Requirement: Start and await a named Job independently

Peira SHALL allow case code to supply a `batch/v1` Job or `v1` Pod at runtime to start a named Job. It SHALL preserve supported worker settings and a caller-supplied Job deadline. Peira SHALL return the Job's Kubernetes identity on submission and SHALL keep observing it while the case does other work. A Job name SHALL identify at most one Job within an attempt.

#### Scenario: Launch a Job with per-step Kubernetes settings

- **WHEN** the driver submits a Job with step-specific environment, mounts, a service account, and `activeDeadlineSeconds`
- **THEN** the Job runs in the assigned namespace with those settings and Kubernetes observes the supplied Job deadline

#### Scenario: Reject a Job targeting a different namespace

- **WHEN** the submitted object explicitly targets a namespace other than its case's assigned namespace
- **THEN** Peira rejects the request before creating the Job

[Runtime Job validation check](../../../../../case_test.go)

#### Scenario: Act on a fixture while a Job runs

- **WHEN** a Job is active, the case has its identity, and a test-owned signal shows that the Job has reached the intended point
- **THEN** the case can act on its fixture before awaiting that same Job and obtain its result when it finishes

### Requirement: Allow raw Jobs and require a structured case verdict

Awaiting a Job identity SHALL return the observed Job outcome, available worker exit status, and artifact locations within the running case. A raw Job SHALL be awaitable without a per-Job JUnit or CTRF report. Peira SHALL retain the container log output and MAY collect a per-Job report when the caller requests one. The driver SHALL provide a structured verdict for the case. Missing case results, unaccounted-for Jobs, and Peira lifecycle errors SHALL prevent a passing case verdict.

#### Scenario: Pass output from an existing binary to the next Job

- **WHEN** a raw `seed` Job terminates and its existing binary has written a handle to the container log
- **THEN** `await` returns the observed status and access to the log, so the driver can recover the handle and put it in the runtime Job object for `read`
- **AND** the driver supplies the structured case verdict and Peira retains the distinct Job observations

#### Scenario: Assert an expected nonzero Job outcome

- **WHEN** a raw Job exits nonzero or reaches its own deadline and the driver asserts that observed outcome as expected
- **THEN** Peira retains the observed Job outcome and uses the driver's structured assertion for the case verdict

[Raw Job outcome checks](../../../../../selftest/case/main.go)

### Requirement: Retain evidence and clean up at case end

Peira SHALL record the case and each started Job's name, Job UID, available Pod identity, outcome, logs, and collected evidence. It SHALL keep artifacts from different Jobs distinguishable. Peira SHALL attempt to collect available evidence before removing the resources that provide it. Peira SHALL own one fixture teardown per case, attempt namespace removal on success, failure, and handled cancellation, and report cleanup errors.

#### Scenario: Cancel while a Job is active

- **WHEN** Peira handles cancellation after `seed` finished and while a second Job is active
- **THEN** Peira stops accepting new Jobs for the case, retains the seed result and available diagnostics from the active Job, records cancellation, and attempts teardown without affecting any concurrently running case outside the cancellation

[Cancellation self-test](../../../../../README.md#self-tests)

#### Scenario: Keep the existing single-Job run path

- **WHEN** a caller runs a workload with existing inline or Pod YAML configuration
- **THEN** the workload still uses its own namespace and normal report and evidence contract
