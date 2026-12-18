# Tasks

## 1. Configuration and reporting

- [x] 1.1 Read source-tree config and select tests by group, name, label, and priority. Verify selection and invalid input handling.
- [x] 1.2 Normalize JUnit and CTRF and export a combined CTRF report. Verify pass, failure, and missing evidence handling.

## 2. Kubernetes execution

- [x] 2.1 Run kapp fixtures and Kubernetes Jobs through kubeconfig in an owned namespace. Verify fixture arguments, report collection, and cleanup through the public command.
- [x] 2.2 Enforce priority and concurrency for ready workloads. Verify that four gated Jobs with a cap of two admit one more when one finishes and report failures with exit zero.
- [x] 2.3 Support exclusive workloads in priority order. Verify draining through namespace cleanup, resumed concurrency, and stopped admission on fail-fast, cancellation, or cleanup failure.

## 3. Prototype acceptance

- [x] 3.1 Supply the small HTTP fixture and a self-test workload covering smoke, parallel, and failure controls in both report formats. Verify that fixture files and test workload can be built or inspected locally.
- [x] 3.2 Run the self-tests against a live Kubernetes context with kapp and verify selection, concurrency, mixed-format reporting, and namespace removal.
