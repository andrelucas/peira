# Tasks

## 1. Pod workload support

- [x] 1.1 Accept Pod YAML for selected tests and preserve workload settings in Jobs. Verify strict parsing, selection, and the generated Kubernetes template.
- [x] 1.2 Route process status, logs, live events, and reports through the selected container. Verify the supported transports with named containers and retain the inline configuration path.

## 2. Live verification

- [x] 2.1 Document the configuration and run a Pod YAML self-test that depends on an init container, configured environment, and a shared volume. Verify evidence and namespace cleanup.
