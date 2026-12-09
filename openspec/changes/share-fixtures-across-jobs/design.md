# Design

## Context

Peira already allocates one namespace per selected test and owns teardown in the scheduler. Its workload method deploys the fixture, starts one Job named `test`, and collects the Job's final report. Sirocco's KV driver renders a namespace-qualified PD address, builds ordinary Job objects, and extracts `open_attempt` from a Job's output to pass to another Job. See [Peira's workload runner](../../../kubernetes.go) and [Sirocco's KV driver](../../../../sirocco/sirocco/integration/kubernetes/kv.py).

## Goals

- Reuse `peira run`, kubeconfig, kapp, ordinary Kubernetes Pod and Job objects, and the existing evidence formats.
- Give test code a way to use a completed Job's artifacts before fixture teardown and to synchronize with a Job that is still active.
- Keep fixture lifecycle code in Peira and domain-specific assertions and mutations in the consuming project.

## Interface

`peira run` supervises a project-owned local case driver. The driver receives its assigned namespace and can use the selected kubeconfig and context for fixture actions. Work that needs cluster-local service access runs in the Job Pods.

- For a generated fixture, Peira allocates the case namespace, then calls a project renderer with that final name. The renderer returns ordinary Kubernetes manifests for kapp. A configured static manifest is also valid input. The driver can launch Jobs once the fixture is ready.
- `start` takes a runtime `batch/v1` Job or `v1` Pod object. Peira derives a Job from Pod input. It uses the assigned namespace and rejects an explicit different namespace. Preserve worker fields such as environment, mounts, service account, and placement, and honor a supplied `spec.activeDeadlineSeconds` on Job input. The case's own deadline still bounds the session. `start` returns the Job name and UID once Kubernetes accepts it. Test code can synchronize on its own signal if it needs the worker to reach a specific point.
- `await` returns the observed Job state, the worker exit status if available, and artifact locations. A raw Job needs no per-Job report. Its output is available through the ordinary Kubernetes container log stream, which can include both stdout and stderr. The driver can read that output and pass its data in the next Job object. A Job that already emits JUnit or CTRF can opt into structured collection. Awaiting the same handle again returns the same result. [Kubernetes container logging](https://kubernetes.io/docs/concepts/cluster-administration/logging/#container-log-streams)
- Peira observes and collects each Job independently of `await`. When the driver requests file evidence, collection lets the companion container finish. Keep each Job's artifacts in its own directory and retain any available evidence at a Job deadline.
- The driver supplies the structured case verdict, including its assertions about raw Job observations. It can assert that a Job's nonzero exit or `DeadlineExceeded` was the expected outcome. Record that Job status alongside the case verdict. A missing or invalid case report and Peira lifecycle errors are case errors.

The local interface is `peira job start` and `peira job await`, backed by a private Unix socket. `start` reads a single YAML or JSON object from stdin. `await` takes the Job name and UID and returns JSON with paths relative to `PEIRA_CASE_DIR`. The renderer supplies YAML on stdout. The case driver writes its configured JUnit or CTRF report to `PEIRA_REPORT_PATH`. [CLI and configuration reference](../../../README.md#multi-job-cases)

The supported Job shape is one non-retrying worker Pod, with optional init containers and additional containers. Peira validates the selected worker, rejects another namespace, and requires Kubernetes-generated selectors and Peira-owned cleanup. The Job's own active deadline and the overall case deadline are both in force.

## Lifecycle

Admission holds a slot from namespace creation through cleanup verification. Peira supplies the namespace to the renderer and deploys the resulting fixture with kapp before opening Job operations. A renderer failure ends setup and triggers namespace cleanup. Fixture replacement is an operation in the project's test code. In the acceptance case, Kubernetes replaces the KV Pod and the project observes the replacement Pod UID and unchanged PVC UID.

On case completion, failure, or handled cancellation, stop taking new Job requests and account for every Job already started. Give collectors a bounded window to copy available evidence while Pods still exist. Resolve remaining Jobs, then run fixture cleanup once through the case owner and verify removal of the original namespace. An active Job left unfinished when the case closes is recorded as such. A driver exit code by itself cannot supply a passing result for the case.

## Verification

[Peira's case self-test](../../../selftest/case/main.go) passed twice concurrently on Docker Desktop. It rendered the allocated namespace into the service endpoint, passed a raw seed handle to a new Job after Pod replacement, and checked that the PVC UID was unchanged. It also verified replacement during an active Job, an expected nonzero exit, and `DeadlineExceeded` under a caller-supplied deadline. Separate controls verified renderer failure and cancellation with a running Job. The existing smoke, Pod YAML, and full evidence groups also passed.
