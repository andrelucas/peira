# Tasks

## 1. Live diagnostics

- [x] 1.1 Follow the Job's Pod logs for opt-in Go events and display and retain the first named failure. Verify output attribution and early display with a controlled stream.
- [x] 1.2 Add fail-fast admission and preserve final evidence. Verify that queued work is accounted for, admitted work finishes, default admission continues, and a live failure followed by a passing report fails the run.

## 2. Live cluster check

- [x] 2.1 Add a live-failure self-test and usage instructions. Verify the diagnostic while its Kubernetes Job is active and check its final result and namespace cleanup.
