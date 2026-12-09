# Design

## Context

Peira currently builds a one-container Pod template for each Job. Sirocco and other projects already describe richer test execution settings using Kubernetes objects.

## Decisions

- Resolve `pod` from the source-tree root and decode the selected file as one `v1` Pod with strict Kubernetes field decoding. Use its spec, labels, and annotations as the Job template. Peira chooses the workload and namespace identity and the Job controller assigns its selector labels.
- Select the only ordinary container by default, or `test` when a Pod has several. `container` can select any ordinary container by name. The selected container supplies the structured report, process status, and test events. Keep the Pod's init containers and other ordinary containers available to the Job.
- Peira sets the Pod restart policy to `Never` and defaults service-account token mounting to false. A template can explicitly opt into its service account's token. Peira supplies report and run environment variables to the test container and preserves its custom termination message path for inline reports.
- Evidence mode attaches the evidence volume to the selected container and preserves other mounts and Pod security settings. Reserve the collector name, evidence volume name, and the selected container's evidence mount path when evidence is enabled.

## Verification

[Go tests](../../../pod_test.go) verify decoded settings, container selection, and preflight validation. The [Pod YAML self-test](../../../.peira/workload-pod.yaml) passed on Docker Desktop. The run retained the selected worker's log and JUnit evidence and removed its namespace. Both existing inline smoke workloads also passed.
