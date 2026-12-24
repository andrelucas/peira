# Peira

Peira runs tests on Kubernetes with one command from the source-tree root. It uses kubeconfig for cluster access and kapp to deploy fixtures from Kubernetes YAML.

Install the CLI with Go 1.25 or later.

```sh
go install github.com/andrelucas/peira@latest
```

Use `peira -h` to find commands and examples, and `peira run -h` to see the options for a command. `peira version` or `peira --version` shows the installed binary's version and source revision when available.

To build and run from this checkout, use the source-tree self-test configuration.

```sh
go build -o peira .
./peira run --context docker-desktop
```

Peira reads [`.peira/config.yaml`](.peira/config.yaml). Workloads declare either an inline image and command or a `pod` file, and choose `junit` or `ctrf` as their report format. `--group` selects a group, `--filter` matches part of the test name, and `--label` matches one label. Without a group override, Peira uses `defaultGroup` if configured. The `concurrency` limit counts each test from namespace creation through verified namespace removal. Higher `priority` values are admitted first.

Set `exclusive: true` on a workload or driver case to run it alone within this invocation. When it reaches the front of the priority queue, Peira waits for active workloads to finish and verifies their cleanup before starting it. Later workloads wait until the exclusive workload's namespace is reclaimed. A cleanup failure stops further admission. The selection and outcomes go into the same run report, where exclusive workloads are marked in `results.extra.workloads`. Cluster resource requests still govern Pod placement across invocations.

Each disposable namespace has a unique name and a `peira.dev/test` label that appears in the **Labels** column of Headlamp's Namespaces list. The label value fits Kubernetes label rules, so `smoke/health` appears as `smoke-health`. The `peira.dev/test` annotation contains the exact configured workload or case name. Use `kubectl` to see those exact names.

```sh
kubectl get namespaces -l app.kubernetes.io/managed-by=peira \
  -o 'custom-columns=NAMESPACE:.metadata.name,TEST:.metadata.annotations.peira\.dev/test'
```

By default, test containers write one report smaller than 4 KiB at `PEIRA_REPORT_PATH`. Peira combines reports into CTRF 0.3.0 and keeps raw reports and logs in `.peira/results/`. It accepts JUnit XML and CTRF 0.2.0 and 0.3.0. Peira exits zero for a complete run with zero failures.

Set `events: test2json` on a workload that writes Go test events as JSON lines to container output. Peira prints the first named failure and its available assertion output while the Job is running. The workload also supplies its final JUnit or CTRF report. With `--fail-fast`, Peira stops admitting queued workloads after a failure, lists them as `not_run`, and lets admitted workloads finish and clean up.

## Workload order

`peira run` starts longer workloads first by default. With `--fail-fast` it starts shorter workloads first. Use `--order longest`, `--order shortest` or `--order declared` to choose independently of failure policy.

```sh
peira run --group parallel --fail-fast --order longest
peira run --group parallel --order shortest
```

Higher priorities still go first. Within each priority, Peira leaves exclusive workloads in place and sorts the workloads between them. Duration ordering puts new workloads first and keeps ties in declaration order. Without history, both modes behave like `--order declared`. The terminal view shows the same queue.

Peira estimates each workload's duration from the median of its last five complete runs in this checkout. Timing starts at admission and ends after verified namespace removal. A completed assertion failure counts. Interrupted, incomplete, skipped and unstarted workloads don't count. Neither do `once`, `debug`, `--root` or `--replay`.

Peira saves the samples by workload name in `.peira/results/durations.json`, even with `--order declared` or a custom report directory. A fresh checkout starts with no samples. `peira clean` preserves the file. Remove it to reset the estimates.

## Terminal view

Use `peira run --ui --group smoke` in a terminal. Selection works as usual, including `--filter`, `--workload` and `--root`. Omit `--ui` for plain progress, including in CI.

The view shows queued workloads, setup, execution and cleanup. Each workload's timer runs from admission through namespace cleanup. The counter above the list shows the selected workload's position.

Use **Tab** or **Shift+Tab** to switch between Workloads and Logs. The highlighted heading shows which pane has focus. Each pane has its own scrollbar when its contents don't fit.

| Keys | Workloads | Logs |
| --- | --- | --- |
| ↑ / ↓ | Select the previous or next workload, wrapping at either end | Scroll one line |
| Page Up / Page Down | Move one page through the list | Scroll one page |
| Home / End | Select the first or last workload | Jump to the oldest available line or resume following the log |

Enter toggles log zoom and focuses Logs. Use ←/→ to switch between worker Jobs, fixture containers, kapp and driver logs. Scrolling back pauses the display on a snapshot while the run continues. Tab preserves your place. Esc returns to Workloads and follows the current Job.

The viewer keeps up to 128 KiB of recent text per source in memory. Live Pod logs are best effort. The normal collection of worker logs and evidence runs independently. Ctrl+C cancels the run and lets Peira clean up. On completion Peira restores the terminal and prints the verdict and report path.

## Resume a run or retry failures

Ctrl+C in either view stops admission, lets Peira clean up and writes the report. The command exits 130 and sets `results.extra.cancelled` to `true`. A normal test failure or timeout exits 1.

Use the report path printed by Peira. The two options work independently or together.

```sh
report=.peira/results/run-123/report.json
peira run --retry-failed "$report"
peira run --resume "$report"
peira run --resume "$report" --retry-failed
```

| Options | What runs | What counts in the new report |
| --- | --- | --- |
| `--retry-failed REPORT` | Only failed workloads, using the current build | Only the new results |
| `--resume REPORT` | Work left unfinished by cancellation or fail-fast | Earlier completed results, including failures, plus the new results |
| `--resume REPORT --retry-failed` | Failed workloads first, then unfinished work | The retry replaces the earlier failure. Other completed results carry forward. |

To check a fix, use `--retry-failed REPORT` alone. Peira selects the failed workload names in the current configuration and records the source run ID in `results.extra.retryOf`. Each selected workload runs in full, including a multi-Job case. A named live test failure counts even if the worker was interrupted before writing its final report. An execution error alone does not identify a failed test.

With `--resume`, use the same Kubernetes context and project inputs. Peira checks the selected workloads, templates, declared images, fixture inputs and any selected roots and binary digests before admission. For drivers it checks the commands and regular files supplied as arguments. Keep external driver inputs stable and pin images by digest when tags can move.

You can add `--ui`, `--order`, `--fail-fast` or `--output` to any of the three commands. Retries take precedence within each priority level and stay on their side of exclusive workloads. Peira uses the usual ordering within each group and fills available slots without waiting for all retries to finish. `--fail-fast` stops admission on new failures.

Each resume writes a new combined report. `results.extra.resumedFrom` names the preceding run. A retained workload's `originRunId`, namespace, Job and Pod identities identify the attempt that produced it. If interrupted again, resume from the latest report.

Resume before starting a fresh run or using `peira clean` to keep the raw evidence. Peira carries available files into the new result directory. A report alone cannot restore expired files.

## One-off workloads

Use `peira once` to run a command in its own namespace without a `.peira/config.yaml`. Supply an image the cluster can run and pass the command and arguments after `--`.

```sh
peira once --image busybox:1.37.0 -- echo hello
peira once --image golang:1.25 --workspace . --events test2json -- go test -json -race -count=1 ./...
```

`--workspace` uploads a writable snapshot and uses it as the command's working directory. It includes uncommitted, untracked, and ignored files in the chosen directory. Peira excludes Git metadata and its results directories and limits the tar archive to 256 MiB. Without `--workspace`, the command uses the image's working directory. Workspace upload and event collection use a pinned Linux BusyBox helper and require permission to exec into Pods in the disposable namespace.

A plain command produces one named result from the observed exit status. With `--events test2json`, Peira shows the first failing assertion live, then uses the complete captured Go stdout to record named tests and subtests. Build failures and incomplete streams fail the run. The saved evidence archive contains `events.jsonl` and `stderr.log`.

The command prints the paths to its CTRF report, worker log, and any evidence archive. `--name` overrides the name derived from the executable. `--timeout` bounds cluster setup and execution and defaults to 10 minutes. The kubeconfig options and `--output` work as they do for `peira run`.

## Run results for other tools

Peira prints the path to a CTRF `report.json` for each invocation. Give that file to a results consumer, or keep the whole run directory alongside it for raw reports, worker logs, and available evidence.

In the default `.peira/results/` directory, `peira run`, `peira once` and `peira debug` keep each combined `report.json`. The next fresh default run removes temporary files from completed runs, including raw reports, logs and `evidence.tar`. Resuming defers that cleanup. Use `peira clean` to do the same locally without starting a run. Active runs and older runs without a cleanup list are left alone.

To keep a complete run, pass `--output PATH` or copy the run directory before cleanup. Artifact paths in older reports may refer to files that have expired.

The report includes the run ID, start and stop times, normalized test IDs and outcomes, and execution errors. `results.extra.workloads` records each workload's collection time, artifact directory, and the observed Job, Pod, and image identities when available. Cases retain the identities of their individual Jobs. `results.extra.sourceCommit` records the source checkout's Git commit when available, including the checkout supplied through `peira once --workspace`. External consumers own report rendering and comparisons across runs.

## Full-sized evidence

Set `evidence: true` on a workload to write its report to a file at `PEIRA_REPORT_PATH`. Put the raw event file and any selected diagnostics in `PEIRA_EVIDENCE_DIR`. Go test events can still go to container output for live feedback. A workload can tee them into the evidence directory to retain the full stream through log rotation.

Peira retrieves `evidence.tar` through Kubernetes Pod exec and saves a separate copy of the report. The archive is limited to 128 MiB and the report to 32 MiB. Evidence collection has a 30-second window independent of test execution. When the worker exits within its execution window, Peira gives sidecar release and Job completion a fresh 30 seconds after collection. Errors identify the phase that failed. For unsuccessful runs, the result directory also contains available namespace Pod status, events, and logs. The cluster needs access to Peira's pinned BusyBox companion image, and the kubeconfig identity needs permission to exec into Pods and list namespace events.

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

## Exact selection and replay

Set `inventory` on a workload to the source-relative path of a JSON file generated by your build. For a compiled Go test binary, use `-test.list .` to get its top-level test names and SHA-256 to identify the binary. One inventory describes one binary.

```json
{
  "roots": ["TestCopy", "TestCopyWithRestart"],
  "binarySha256": "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
}
```

Peira passes the selected names as a JSON array in `PEIRA_ROOTS`. For Go, pass `-test.run=$(PEIRA_TEST_RUN)` as one item in the worker's Kubernetes `command` or `args`. It expands to a quoted, anchored pattern. A root is a top-level test such as `TestCopy`. Selecting it includes its subtests. A regular group run selects every name listed in each workload's inventory.

```sh
peira run --workload integration/copy --root TestCopy
peira run --workload integration/copy --root TestCopy --replay .peira/results/run-123/report.json
```

The first command selects the test on the current build. The second requires that the earlier report selected it and that the current workload template, fixture inputs, and supplied binary digest match the earlier attempt. Omit `--root` during replay to use the workload's entire recorded selection. Replay pins the worker image by digest and checks the observed digest. If Kubernetes only reported a local image ID in the earlier run, replay requires an image reference already pinned by digest in the original workload configuration. Ensure that image is available to the cluster.

The combined report has a fresh `runId` for each attempt and `results.extra.replayOf` for a replay. `results.extra.workloads` includes the exact selection, fixture and template digests, and available Job and Pod UIDs and worker image digest. The `artifactDir` entry points to the workload's captured outcomes relative to `report.json`. A separate checker can compare `selection.roots` against the raw report or Go event stream to find missing, duplicate, skipped, or unfinished tests. For a complete event stream, retain it in `PEIRA_EVIDENCE_DIR` as well as writing it to container output.

## Multi-Job cases

Use `driver` when a test needs several Jobs against the same fixture. `peira run` allocates one namespace and one concurrency slot for the case, deploys the fixture once, runs the driver locally, and owns Job collection and cleanup. Group selection and the run timeout apply to the case.

```yaml
tests:
  - name: case/continuity
    groups: [case]
    fixtureRenderer: [selftest/peira-case, render]
    driver: [selftest/peira-case, drive]
    report: junit
```

A `fixtureRenderer` command runs from the source root after allocation. It gets `PEIRA_NAMESPACE` and writes ordinary Kubernetes YAML to stdout. It can embed the assigned namespace in application config, such as `case-fixture.<namespace>:8080`. Peira sends the successful render to kapp before starting the driver. A case can use a static `fixture` from the config in place of `fixtureRenderer`.

If a fixture Service must select Pods created later by the case driver, set `kapp.k14s.io/disable-default-label-scoping-rules: ""` under the Service's `metadata.annotations` to preserve its declared selector. [kapp label scoping rules](https://carvel.dev/kapp/docs/v0.64.x/config/#labelscopingrules)

The driver receives `PEIRA_NAMESPACE`, `PEIRA_CONTEXT`, and `PEIRA_KUBECONFIG` when the caller supplied an explicit kubeconfig path. Standard kubeconfig environment and defaults are inherited. `PEIRA_BIN` points to the running Peira executable. Its `job` commands connect to the supervising case through a private local Unix socket inherited from the driver environment.

```sh
seed_uid=$("$PEIRA_BIN" job start < seed-job.yaml | jq -er .uid)
"$PEIRA_BIN" job await seed "$seed_uid"
```

`start` accepts one `batch/v1` Job or `v1` Pod in YAML or JSON on stdin. Set `metadata.name` to a unique name within the case. Peira submits it in the case namespace and preserves Kubernetes worker settings and a Job's `spec.activeDeadlineSeconds`. Jobs use one non-retrying Pod with `restartPolicy: Never`. They use Kubernetes-generated selectors and stay under Peira's cleanup, so automatic Job TTLs and custom Job controllers are rejected. For several containers, pass `--container NAME` or name the worker `test`.

`await` returns JSON with the observed Job `condition`, Job and Pod UIDs, and the worker's `exitCode` when available. `log`, `report`, and `evidence` are paths relative to `PEIRA_CASE_DIR`. The `log` file holds the Kubernetes container log stream. A raw Job needs only its existing binary. Use `--report junit` or `--report ctrf` for a worker that already writes a report, `--evidence` for files written under `PEIRA_EVIDENCE_DIR`, and `--events test2json` for live Go failure output. A successfully observed failed Job is still a successful `await` request, with `status: failed` in the JSON.

The driver writes the case's JUnit or CTRF report to `PEIRA_REPORT_PATH`. It can use the observed Job exit status and log to make assertions. Peira records each Job separately under `results.extra.workloads[].jobs`. Job collection and cleanup errors affect the case verdict.

### Worked example with a shared fixture

Build the [case self-test](#self-tests), then run one case and note the `Report:` path it prints.

```sh
./peira run --context docker-desktop --workload case/continuity
```

Both workers use the same `case-fixture` Service on port `8080` in the case namespace. The driver starts `seed` once kapp reports the fixture ready, saves its Job UID, and awaits it to read a handle from its log. It then starts `overlap` with that handle and saves its Job UID. The `overlap` worker polls the Service for a replacement Pod UID before trying the read. The driver sees the worker's waiting message, replaces the fixture Pod, and awaits `overlap`. The Service name and port stay fixed throughout. [Case driver](selftest/case/main.go) · [Worker readiness check](selftest/case_worker.go)

Each `jobUid` below matches the `uid` returned by `job start` and passed to `job await`. The query shows both Jobs in their shared namespace, along with their worker Pod UIDs and log paths relative to `report.json`.

```sh
jq '.results.extra.workloads[]
    | select(.name == "case/continuity")
    | {namespace, artifactDir} as $case
    | .jobs[]
    | select(.job == "seed" or .job == "overlap")
    | {namespace: $case.namespace, job, jobUid, podUid, status,
       log: ($case.artifactDir + "/" + .log)}' PATH_TO_REPORT
```

## Debugging a test

`peira debug` uses the selected workload's normal fixtures and starts a worker under a project-supplied debugger. For a multi-Job case, use `--job NAME` to target one Job. The project supplies the debugger, test binary, symbols, and native test arguments.

Configure named `debug` profiles on the workload. The C++ self-test uses this profile.

```yaml
debug:
  lldb:
    command: [/usr/local/bin/start-lldb]
    args: [/usr/local/bin/native-cpp]
    port: 2345
    protocol: gdb-remote
    readyLog: 'LLDB listening on '
```

`command` replaces the selected worker's executable. Omitted `args` and `image` keep the worker's configured values. Peira sets `PEIRA_DEBUG_PORT` from `port`. Start the debugger listening on loopback inside the Pod and emit the `readyLog` marker once it can accept a connection. This lets Peira wait without opening a debugger client connection.

```sh
peira debug --workload debug/cpp --debugger lldb --local-port 53127 --json
```

`--debugger` selects a configured profile and can be omitted when there is only one. Peira allocates a free loopback port when `--local-port` is omitted or zero. It forwards the port to the selected Pod using kubeconfig. Connect LLDB, GDB, or a compatible frontend to the returned address using the profile's protocol. With `--json`, stdout carries the `debug_ready` and `debug_finished` events as JSON lines and stderr carries run progress. The ready event and the Job's `debug.json` contain the address, protocol, Job and Pod UIDs, and artifact directory.

The configured run timeout bounds startup. `--session-timeout` defaults to 30 minutes after the debugger is ready. A case driver also receives `PEIRA_DEBUG_JOB` and `PEIRA_DEBUG_TIMEOUT` so it can account for its own waiting limits. The test harness controls any deadline inside its own process. On completion, Peira collects the normal report. Cancelling records an interrupted attempt and retains available logs and evidence before cleanup. Use a fresh selection when the debug profile specifies a separate image. Replay requires the original worker image.

### Attach to a running child process

Start the case with `--attach` to run its normal worker command with optional debugger attachment. When Peira observes the running worker, it emits `debug_target` with a `session` path. Wait until the behavior you want to inspect occurs, then select the process inside that worker. If the Job finishes without an attachment, the run keeps its ordinary verdict and exit status.

```sh
peira debug --attach --workload debug/live-child --job worker --debugger delve --json
peira debug attach --session PATH_TO_DEBUG_TARGET --process /usr/local/bin/stalled-worker
```

`debug attach` accepts one exact absolute executable path or an explicit `--pid`. Executable lookup uses `sh` and `readlink` in the worker. If several processes use the same executable, use `--pid` to choose one. The command returns the `debug_ready` JSON with the resolved PID. The original Job and Pod keep running in the original fixture namespace.

For live attach, a profile supplies `attachCommand`. Peira substitutes `{pid}` and `{port}` in its literal arguments, runs it in the selected worker, and watches its output for `readyLog`. The bundled Delve profile runs `dlv attach` and retains its output separately in `debuggerLog`. The worker image needs the debugger installed. The profile can set `ptrace: true` to add `SYS_PTRACE` to that debug worker if the cluster's security policy permits it. The kubeconfig identity needs access to `pods/portforward` and, for live attach, `pods/exec`.

In attach mode the session timeout starts at `debug_target`, allowing time for the worker to reach the state you want to inspect. Peira accepts one successful debugger launch per attempt. After it finishes or you cancel the case, Peira closes the tunnel and collects the normal artifacts and any available debugger log.

## Self-tests

To try the terminal view from this checkout without a cluster, run the demo in a terminal.

```sh
go test -tags uidemo -run TestUIDemo -timeout 0
```

It shows 83 simulated workloads with long and short names, failures and streaming worker and fixture logs. Press ↑ on the first row to wrap to the last, then Tab to focus Logs. Try ←/→ to switch sources, Page Up to scroll back and End to follow. Ctrl+C exits. The demo keeps everything in memory and leaves existing results alone.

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

The `replay` group builds two top-level Go tests and reads their names from the compiled binary. One deliberately fails a subtest. Build the smoke image above for its fixture, then build the replay worker and generate its inventory. Use the cluster architecture for `GOARCH` and build `peira` first.

```sh
CGO_ENABLED=0 GOOS=linux go test -c -o selftest/replay/replay.test ./selftest/replay
CGO_ENABLED=0 GOOS=linux go build -o selftest/replay/test2json cmd/test2json
docker build -t peira-selftest:replay-v1 -f selftest/replay/Dockerfile selftest
docker run --rm --entrypoint /replay.test peira-selftest:replay-v1 -test.list . |
  jq -Rn --arg binarySha256 "$(shasum -a 256 selftest/replay/replay.test | cut -d ' ' -f 1)" \
    '{roots: [inputs], $binarySha256}' > selftest/replay/inventory.json
./peira run --context docker-desktop --group replay
./peira run --context docker-desktop --workload replay/compiled --root TestSelection --replay PATH_TO_REPORT
```

Both runs should exit `1`. The replay's archived `events.jsonl` should contain `TestSelection` and `TestSelection/footprint`. `TestSelectionSibling` should appear in the original run only.

The `case` group runs two isolated cases in parallel. It needs a default StorageClass. Each case checks the rendered fixture address, reads an old handle after replacing its PVC-backed fixture Pod, and observes an expected raw Job failure and a Job deadline. The `case-cancel` group writes `cancel-ready` in its case directory while a Job is active. Interrupt Peira at that point to exercise partial evidence and cleanup. The `case-render-error` group exercises cleanup after a renderer emits partial YAML and exits unsuccessfully.

```sh
go build -o selftest/peira-case ./selftest/case
CGO_ENABLED=0 GOOS=linux go build -o selftest/peira-selftest ./selftest
docker build -t peira-selftest:case-v1 selftest
./peira run --context docker-desktop --group case
```

Build the smoke fixture image above before running the Rust or live attach cases. Build the native test images and local driver from this checkout.

```sh
go build -o selftest/peira-debug-case ./selftest/debug/case
docker build -t peira-debugtest:v2 selftest/debug
docker build -t peira-live-debugtest:v1 selftest/debug/live
./peira debug --context docker-desktop --workload debug/cpp
./peira debug --context docker-desktop --workload debug/rust --job worker
```

For C++ or Rust, load the matching `native-cpp` or `native-rust` executable from the image's `/usr/local/bin` into your local LLDB and connect with `gdb-remote ADDRESS`. Both binaries retain debug information. Break on `cpp_checkpoint` or `rust_checkpoint`, inspect `value`, then continue to the final report. For live attach, the Go child waits at `main.waitForRelease`. After inspecting it with Delve, create `/tmp/peira-release` inside the worker and continue. The child will write its original report. [Native test sources](selftest/debug) · [Live child source](selftest/debug/live/stalled.go)

`go test ./...` checks config selection, both report formats, replay input validation, and namespace admission and cleanup using controlled Job completion.
