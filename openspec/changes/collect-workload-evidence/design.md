# Design

## Context

The prototype imports reports from Pod termination messages. A workload with a larger report or diagnostic files needs a file transport that works through kubeconfig on a remote cluster.

## Decisions

- Set `evidence: true` to give the test a shared `emptyDir` at `PEIRA_EVIDENCE_DIR`. The workload writes its configured report to `PEIRA_REPORT_PATH` inside that directory. It can save its raw events and selected artifacts alongside the report.
- Use a regular BusyBox companion container with a read-only mount of the evidence directory. It stays available after the test container exits. Peira streams a tar archive through Kubernetes Pod exec, acknowledges collection so the companion can exit, and checks the Job outcome. Kubernetes WebSocket exec uses SPDY fallback on compatible upgrade errors.
- Use a 30-second evidence collection window independent of the test deadline, followed by a fresh 30-second window to release the companion and observe the terminal Job state when the worker has exited. Include both windows in Peira-managed Job deadlines. Keep explicit case Job deadlines. Identify test execution, evidence collection, and Kubernetes Job completion errors separately. After an unsuccessful workload, collect namespace Pod status, events, and available container logs with a separate bounded request before cleanup. Kapp deployment output is already retained.
- Save the archive as `evidence.tar` and copy the regular report member to the run directory for parsing. Keep archived artifacts as supplied and bound the archive at 128 MiB and the report at 32 MiB. Missing, damaged, or incomplete evidence produces a non-passing verdict and leaves any retrieved bytes available.

## Verification

The [archive tests](../../../evidence_test.go) exercise both report formats and reject invalid report entries. The [evidence self-test group](../../../.peira/config.yaml) runs both reports with hundreds of cases, a raw event file, and a diagnostic file. On Docker Desktop also verify a timeout with partial evidence and a fixture failure before test submission.
