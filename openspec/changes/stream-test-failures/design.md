# Design

## Context

Peira collects JUnit and CTRF reports at Job completion. A Go workload can also write `test2json` events to the test container's stdout or stderr using its existing runner.

## Decisions

- Add `events: test2json` to a workload to enable live observation. Follow the `test` container logs of a Pod owned by the Job. Correlate output by Go package and full test name, keep a bounded diagnostic tail, and display the first named `fail` event per workload. Keep the diagnostic, including the source Job and Pod identifiers, in the consolidated report.
- Keep Pod log observation concurrent with Job completion and final report collection. Stop following the stream when collection finishes. A stream interruption can delay feedback and the terminal report still supplies the final outcome. Treat a passing final report following a live failure as an evidence error.
- Add `--fail-fast`. Close admission when a live assertion fails or an admitted workload returns a failure. Workloads that already reserved a slot continue through collection and verified cleanup. The final report lists queued entries as `not_run` with reason `fail-fast`.

## Verification

The [controlled API test](../../../kubernetes_test.go) holds the failing Job open and releases an admitted peer. It checks the early diagnostic, both admission modes, and cleanup. The [live self-test](../../../selftest/main.go) emits a named failure before a final CTRF report.

The next change will address full-size reports and artifact collection on timeout.
