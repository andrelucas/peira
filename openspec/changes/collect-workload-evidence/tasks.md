# Tasks

## 1. Evidence collection

- [x] 1.1 Collect opted-in workload evidence through the Kubernetes API and import full-size JUnit and CTRF reports. Verify a large report in each format and reject malformed, missing, or ambiguous report entries.
- [x] 1.2 Keep a separate bounded evidence window before cleanup for timed-out or unsuccessful workloads. Verify that fixture setup failures and timed-out Jobs leave available diagnostics.
- [x] 1.3 Give Job completion a fresh window and verify that execution, collection, and completion failures remain distinct while evidence is retained.

## 2. Live verification

- [x] 2.1 Document the workload contract and exercise full-size reports, timeout evidence, and fixture failure on a live Kubernetes cluster. Verify the final verdict and disappearance of the disposable namespaces.
