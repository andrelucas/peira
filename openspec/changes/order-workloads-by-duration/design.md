# Design

## Context

Peira already records workload admission, collection and finish times. A concurrency slot remains occupied through namespace removal, including for a driver case with multiple Jobs.

## Goals / Non-Goals

Change the queue before the CLI opens the view or starts execution. Keep the existing scheduler, fail-fast mechanism, one CTRF report and project inputs. Failure prediction and cross-project history are outside this change.

## Decisions

- Use the Go standard library and the existing Peira Go 1.25 module. Sort stably after selection, within contiguous equal-priority groups separated by exclusive workloads.
- Keep up to five samples in milliseconds per configured name in `.peira/results/durations.json` in the checkout. Use their median. This bounds storage and startup work independently of report size and count.
- Record new observations from full workloads after successful cleanup. Keep completed results from a run that stops admitting other work. Record even in declared mode. A project can keep collecting reports in a custom output directory.
- Publish timing updates atomically. Peira owns this disposable local file and readers can fall back to cold starts.

## Risks / Trade-offs

A new checkout starts in priority and declaration order. Renaming workloads loses their history. Reusing names for very different workloads or changing clusters can temporarily bias estimates until newer samples replace older ones.
