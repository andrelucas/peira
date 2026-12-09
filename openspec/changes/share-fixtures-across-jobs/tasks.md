# Tasks

## 1. Case execution

- [x] 1.1 Finalize the project renderer and driver interfaces, including runtime Kubernetes object input and the structured case report.
- [x] 1.2 Allocate the namespace before fixture rendering and keep deployment under the case lifecycle. Verify namespace-qualified application config, renderer failure cleanup, one deployment, and compatibility with static fixtures and the single-Job path.
- [x] 1.3 Start runtime Pod or Job objects and await by Job identity. Verify preservation of worker environment, mounts, service account and Job deadline, rejection of another namespace, and fixture activity during an active Job.
- [x] 1.4 Return raw Job status and log artifacts, collect optional per-Job reports, and import the driver's structured verdict. Verify handoff from an unchanged binary and an expected nonzero or deadline outcome.
- [x] 1.5 Handle case completion, failure, and cancellation. Verify per-Job evidence, fixture and namespace cleanup, and concurrent case isolation.

## 2. Acceptance

- [x] 2.1 Run a Peira self-test against a rendered PVC-backed fixture. Pass a handle from a raw seed Job into a runtime read Job after fixture Pod replacement, check the original PVC UID, and retain the structured case verdict.
- [x] 2.2 Record how the Sirocco maintainer can run the KV acceptance case with the same interface and inspect the resulting evidence.
