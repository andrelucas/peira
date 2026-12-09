# Proposal

## Why

A stateful test may need to change a running fixture between Kubernetes Jobs or while one is active. Sirocco's KV continuity check needs a handle issued before a Pod replacement and a fresh client Job to use that handle after replacement on the same storage claim.

## What Changes

- Give a multi-Job case one disposable namespace and one kapp fixture deployment for its entire lifetime. Give the project fixture renderer the assigned namespace before deployment.
- Give the project separate operations to start a named Job from Pod or Job data supplied at runtime and await its result and artifacts. Preserve caller-supplied worker settings and requested Job deadlines.
- Allow an existing binary to supply an exit status and logs to the case driver. The driver supplies the structured case verdict. A Job may also supply its own JUnit or CTRF report.
- Retain individual Job identities, statuses, logs, and available reports and evidence. Reclaim the shared fixture after the case finishes, fails, or is cancelled.
- Count the case against the existing concurrency limit through verified namespace removal. Independent cases retain their own fixture and namespace.

## Capabilities

### New Capabilities

- `case-scoped-fixtures` covers the shared fixture lifetime, the Job interface available to project tests, and evidence and cleanup across Jobs.

### Modified Capabilities

None.

## Impact

Peira owns case admission, namespace allocation, fixture deployment, Job creation and observation, evidence collection, and cleanup. Project code owns fixture rendering, the order of operations, the meaning of data passed between Jobs, fixture mutations, and the structured case verdict. The existing single-Job workflow remains available, including for independent Testbed Jobs.
