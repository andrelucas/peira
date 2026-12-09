# Design

## Context

Peira already owns Job execution and combines JUnit or CTRF reports. Projects such as Sirocco list top-level tests when they compile a test binary and can check the raw event streams against that list.

## Goals

- Keep inventory generation and interpretation of project-specific outcomes with the project.
- Make a recorded selection inspectable even if the Job failed, the run timed out, or fail-fast left the workload queued.
- Replay an exact root with the same declared inputs and worker build.

## Decisions

- An optional `inventory` path points to JSON with `roots` and `binarySha256`. One workload corresponds to one compiled artifact. Peira supplies ordered `PEIRA_ROOTS` JSON and a quoted, anchored `PEIRA_TEST_RUN` expression. Projects can pass the expression directly to Go's `-test.run` through Kubernetes argument expansion.
- `peira run --workload NAME --root ROOT` selects a single root in the current build. Adding `--replay REPORT` names the earlier Peira report and requires matching workload template, fixture bytes, and supplied binary digest. Omitting `--root` uses all of the named workload's recorded roots in order. The new attempt links to the earlier top-level `runId` through `results.extra.replayOf`.
- Store planned selection and observed identity in `results.extra.workloads`. Include the output directory relative to `report.json` once created. Keep the existing raw report, log, and archive formats.
- Hash the effective worker template before supplying the selection, replay image, or per-run namespace. Hash kapp inputs by content. Report the selected container's Kubernetes image ID and SHA-256 when available. Use a runtime repository digest or a digest already present in the configured image reference for replay, and compare the observed digest in the new attempt to the recorded one.

## Risks and trade-offs

- Some runtimes only return a local image ID. A tagged workload with only that observation cannot be pinned for replay. The source image can be configured by repository digest.
- The inventory's digest is supplied by the project. A fixture hash identifies the manifest inputs. Projects can pin fixture and sidecar images and capture test-binary checks in their own evidence when required.

## Verification

[Go tests](../../../selection_test.go) cover inventory validation, exact matching, and replay preflight. [The scheduler test](../../../kubernetes_test.go) covers planned selections for queued workloads and observed identities for admitted workloads. The [compiled Go self-test](../../../selftest/replay/replay_test.go) on Docker Desktop captured the same failing leaf on replay, passed when replaying the sibling alone, and retained raw events that matched the recorded selections.
