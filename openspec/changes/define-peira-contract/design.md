# Design

## Context

Peira’s bundled smoke, parallel, and failure-control tests are reference workloads for design and acceptance. They exercise disposable namespaces, service dependencies, and failure handling through the public interface.

## Goal

Keep enough information alongside direct development for an independent builder to reproduce the agreed behavior and demonstrate it through the public interface.

## Decisions

- Keep observable guarantees and acceptance scenarios together in the OpenSpec capability spec. As executable checks become available, link each to the guarantee it verifies and record how to run it, its required inputs, and the evidence it produces.
- Record ownership at each boundary. Peira owns its run interface. Each consuming project owns its test workload and assertions. Kubernetes supplies workload execution. As the interfaces stabilize, record their formats, required permissions, supported versions, and responsibility for managing test resources.
- Use the spec, dependency information, and acceptance checks as the sources for a future campaign’s obligations inventory. Link to the authoritative requirements so direct development has one place to update them.
- Implement the CLI in Go using `client-go` for cluster access and Jobs. `peira run` reads `.peira/config.yaml` from the source root. The optional `--kubeconfig` and `--context` flags use the standard kubeconfig precedence. Relative manifest paths are resolved from the source root.
- Each test owns a fresh namespace and its own kapp app for any fixture. kapp applies namespaced YAML and waits for readiness. Tests can reuse fixture resource names and ordinary Service ports. Peira deletes the app and confirms namespace deletion using the namespace UID it received at creation.
- Workloads run as ordinary Kubernetes Jobs. The CLI admits selected tests in priority order and counts each towards the run's limit from namespace creation through verified removal. Kubernetes handles Pod placement.
- A workload with `exclusive: true` holds its place at the head of the admission queue until all active workloads have verified cleanup. It holds the queue until its own cleanup is verified. The same scheduler governs single Jobs and multi-Job cases. Cleanup errors stop further admission.
- The prototype accepts one small report per test container through the standard Pod termination message. The container writes it to `PEIRA_REPORT_PATH` with a size below 4 KiB. This lets the caller collect structured results and independent diagnostic logs through kubeconfig. Larger result files need a separate transport decision.
- Import JUnit XML and CTRF 0.2.0 and 0.3.0 into a consolidated CTRF 0.3.0 report. Preserve the inputs in the run’s output directory. Report failures even when the originating workload exits zero, and record fixture, Job, collection, and cleanup errors at run level.
- Write one CTRF receipt and retain the raw reports and evidence for each invocation. Record the source commit when available, observed Job, Pod, and image identities, and the time each workload's outcome was collected. External consumers own rendering and comparisons across runs.

## Prototype acceptance

Use one small HTTP fixture with a Deployment, Service, and ConfigMap. The `smoke` group checks health and the ConfigMap marker. The `parallel` group has four independently named checks, each checking the namespace identity returned by its copy of the fixture on port 8080. The `controls` group supplies a failed result with exit zero in each report format. See the [self-test catalog](../../../.peira/config.yaml) and the [gated admission check](../../../kubernetes_test.go) for the observable checks.

## Candidate acceptance observations

These are discussion points for the run lifecycle. Agreed guarantees belong in the capability spec.

| Scenario | What to observe |
| --- | --- |
| Test assertion fails or the workload cannot start | The caller can identify which occurred from the reported outcome and retained diagnostics. |
| Setup fails partway through, a run times out, or a caller cancels | The reported outcome identifies the cause and records which resources Peira reclaimed or could not reclaim. |
| Concurrent runs share one cluster | Each run uses its own test state and evidence. Cancelling or cleaning up one lets the other continue. |
| A stateful fixture restarts during a test | The test can verify persistence across the restart and its evidence remains available after teardown. |

## Open questions

- Define collection for reports and artifacts larger than the Kubernetes termination message limit.
- Define caller-supplied namespace ownership and recovery after a client disappears.
- Define cluster-wide limits across independently invoked runs.
