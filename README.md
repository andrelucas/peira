# Peira

Peira runs tests on Kubernetes with one command from the source-tree root. It uses kubeconfig for cluster access and kapp to deploy fixtures from Kubernetes YAML.

Install the CLI with Go 1.25 or later.

```sh
go install github.com/andrelucas/peira@latest
```

To build and run from this checkout, use the source-tree self-test configuration.

```sh
go build -o peira .
./peira run --context docker-desktop
```

Peira reads [`.peira/config.yaml`](.peira/config.yaml). Workloads declare either an inline image and command or a `pod` file, and choose `junit` or `ctrf` as their report format. `--group` selects a group, `--filter` matches part of the test name, and `--label` matches one label. Without a group override, Peira uses `defaultGroup` if configured. The `concurrency` limit counts each test from namespace creation through verified namespace removal. Higher `priority` values are admitted first.

By default, test containers write one report smaller than 4 KiB at `PEIRA_REPORT_PATH`. Peira combines reports into CTRF 0.3.0 and keeps raw reports and logs in `.peira/results/`. It accepts JUnit XML and CTRF 0.2.0 and 0.3.0. Peira exits zero for a complete run with zero failures.

Set `events: test2json` on a workload that writes Go test events as JSON lines to container output. Peira prints the first named failure and its available assertion output while the Job is running. The workload also supplies its final JUnit or CTRF report. With `--fail-fast`, Peira stops admitting queued workloads after a failure, lists them as `not_run`, and lets admitted workloads finish and clean up.

## Full-sized evidence

Set `evidence: true` on a workload to write its report to a file at `PEIRA_REPORT_PATH`. Put the raw event file and any selected diagnostics in `PEIRA_EVIDENCE_DIR`. Go test events can still go to container output for live feedback. A workload can tee them into the evidence directory to retain the full stream through log rotation.

Peira retrieves `evidence.tar` through Kubernetes Pod exec and saves a separate copy of the report. The archive is limited to 128 MiB and the report to 32 MiB. File collection has a separate window after test execution times out. For unsuccessful runs, the result directory also contains available namespace Pod status, events, and logs. The cluster needs access to Peira's pinned BusyBox companion image, and the kubeconfig identity needs permission to exec into Pods and list namespace events.

## Pod YAML

Set `pod` to the path of a single `v1` Pod YAML file relative to the source-tree root. Peira uses the Pod's spec, labels, and annotations in a Job in the workload's disposable namespace. The Pod file can describe init containers, env vars, resources, node placement, and volumes using Kubernetes fields. See the [self-test Pod](.peira/workload-pod.yaml).

```yaml
tests:
  - name: pod/configured
    groups: [pod]
    pod: .peira/workload-pod.yaml
    container: worker
    report: junit
    evidence: true
```

Peira reads the report, test output, and exit status from the selected container. If `container` is omitted, it selects the only container in `spec.containers`, or the one named `test` when there are several. The selected container receives `PEIRA_TEST_ID`, `PEIRA_NAMESPACE`, and `PEIRA_REPORT_PATH`, plus `PEIRA_EVIDENCE_DIR` when evidence is enabled.

Peira sets `restartPolicy: Never` and defaults `automountServiceAccountToken` to `false`. A Pod file can opt in to token mounting with `automountServiceAccountToken: true`.

## Self-tests

The local cluster needs permission to create disposable namespaces and manage their contents. Install kapp on the caller's `PATH` and make the self-test images available to the cluster. Docker Desktop's local Kubernetes cluster can use the image tags built below. Set `GOARCH` to the cluster architecture if it differs from the build machine.

```sh
CGO_ENABLED=0 GOOS=linux go build -o selftest/peira-selftest ./selftest
docker build -t peira-selftest:dev -t peira-selftest:live-v1 -t peira-selftest:evidence-v1 -t peira-selftest:pod-v1 selftest
./peira run --context docker-desktop --group smoke --filter read-marker
./peira run --context docker-desktop --group parallel
./peira run --context docker-desktop --group controls
./peira run --context docker-desktop --group live
./peira run --context docker-desktop --group evidence
./peira run --context docker-desktop --group pod
```

The parallel group admits four tests with a two-test limit. Every test uses the same fixture resource names and Service port 8080, and checks that it reached its own namespace. Both controls report a failure while the container exits zero. Peira returns a nonzero status for that run.

The `live` group emits a failed subtest and waits eight seconds before writing its final report. It should display `LIVE FAIL` during that wait and exit `1` after cleanup.

The `evidence` group imports 260 cases from JUnit and 260 from CTRF. Each workload retains its own report, `events.jsonl`, and diagnostic file in `evidence.tar`.

The `pod` group checks an init container's output on a shared volume, environment variables, Pod labels, and a CPU request. It retains the selected worker's JUnit report and log.

`go test ./...` checks config selection, both report formats, and namespace admission and cleanup using controlled Job completion.
