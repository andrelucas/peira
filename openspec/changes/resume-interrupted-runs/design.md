# Design

## Context

A workload occupies one slot through cleanup. Several tests or worker Jobs can share its fixture. Replay selects a workload for another execution. Resume takes the earlier selection as a whole.

## Goals / Non-Goals

Resume after graceful interruption or fail-fast from the saved Peira report. Do not reconnect to Pods, continue inside a workload, or infer progress after a crash without a report.

## Decisions

- Use the existing Go CLI, Kubernetes clients and CTRF 0.3.0 report. Distinguish caller cancellation from the scheduler's internal cancellation and deadlines.
- Recover exact names from the report before applying ordinary admission rules to unfinished work. Check worker templates, inventories, declared image references, fixtures and driver inputs. Dynamic driver behaviour and the contents of unseen mutable image tags remain the project's responsibility.
- Keep previous run IDs, timestamps and worker identities for carried outcomes. Link each new attempt to its immediate predecessor. Preserve available artifacts under the new report before they can expire.
- Let the ordinary scheduler, terminal view and timing history handle only the new work. Fail-fast applies to new failures.
- Standalone `--retry-failed REPORT` selects failed workload names in the current checkout for a fresh run. Combined `--resume REPORT --retry-failed` uses the verified original selection, scheduling retries before unfinished work within each priority and exclusive boundary.

## Risks / Trade-offs

An earlier report can lack enough information to establish compatibility. Accept older reports only when interruption and declared inputs can be established. A report cannot restore evidence already removed.
