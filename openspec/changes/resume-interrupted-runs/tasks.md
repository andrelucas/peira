# Tasks

## 1. Cancellation

- [x] 1.1 Report cancellation separately and test the exit verdict, queued work and cleanup.

## 2. Recovery

- [x] 2.1 Implement and test selection, input checks and classification of prior outcomes.
- [x] 2.2 Carry evidence and outcomes into a fresh report, test repeated resume and document caller behaviour.

## 3. Verification

- [x] 3.1 Verify interruption and resumption through the CLI, run the race suite and validate OpenSpec.

## 4. Retry failed workloads

- [x] 4.1 Select failed names against the current build for standalone retry and allow resume after fail-fast.
- [x] 4.2 Retry failures first on combined resume, preserving input checks, scheduling constraints and a single outcome per workload.
- [x] 4.3 Verify all three commands with tests, live Jobs and the documented examples.
