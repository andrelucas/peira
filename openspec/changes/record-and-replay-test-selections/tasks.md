# Tasks

## 1. Inventory and provenance

- [x] 1.1 Load project inventories, select exact roots, and pass the selection to the worker.
- [x] 1.2 Record intended inputs, Kubernetes identities, and raw outcome paths for each workload.

## 2. Replay and acceptance

- [x] 2.1 Replay a root with a fresh attempt ID and a verified worker image digest. Reject mismatched inputs before admission.
- [x] 2.2 Document usage and verify a real compiled Go test selection, its replay, and independently checked evidence on Kubernetes.
