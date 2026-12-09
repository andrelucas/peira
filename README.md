# Peira

Peira runs tests on Kubernetes with one command from the source-tree root. It uses kubeconfig for cluster access and kapp to deploy fixtures from Kubernetes YAML.

Install the CLI with Go 1.25 or later.

```sh
go install github.com/andrelucas/peira@latest
```

To build and run from this checkout, use the source-tree self-test configuration.

```sh
go build -o peira .
./peira run --context docker-desktop
```

Peira reads [`.peira/config.yaml`](.peira/config.yaml). Workloads declare an image, command, and `junit` or `ctrf` report format. `--group` selects a group, `--filter` matches part of the test name, and `--label` matches one label. Without a group override, Peira uses `defaultGroup` if configured. The `concurrency` limit counts each test from namespace creation through verified namespace removal. Higher `priority` values are admitted first.

Test containers write one report smaller than 4 KiB at `PEIRA_REPORT_PATH`. Peira combines reports into CTRF 0.3.0 and keeps raw reports and logs in `.peira/results/`. It accepts JUnit XML and CTRF 0.2.0 and 0.3.0. Peira exits zero for a complete run with zero failures.

## Self-tests

The local cluster needs permission to create disposable namespaces and manage their contents. Install kapp on the caller's `PATH` and make the `peira-selftest:dev` image available to the cluster. Docker Desktop's local Kubernetes cluster can use the image built below. Set `GOARCH` to the cluster architecture if it differs from the build machine.

```sh
CGO_ENABLED=0 GOOS=linux go build -o selftest/peira-selftest ./selftest
docker build -t peira-selftest:dev selftest
./peira run --context docker-desktop --group smoke --filter read-marker
./peira run --context docker-desktop --group parallel
./peira run --context docker-desktop --group controls
```

The parallel group admits four tests with a two-test limit. Every test uses the same fixture resource names and Service port 8080, and checks that it reached its own namespace. Both controls report a failure while the container exits zero. Peira returns a nonzero status for that run.

`go test ./...` checks config selection, both report formats, and namespace admission and cleanup using controlled Job completion.
