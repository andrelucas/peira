# Design

`peira once --image IMAGE [--workspace DIR] [--events test2json] -- COMMAND [ARG...]` uses the existing kubeconfig and scheduler with a single workload. `--name` labels the attempt, `--timeout` bounds it, and `--output` changes the normal results directory. A command with no workspace uses the image's working directory. The current directory needs no Peira configuration.

Prepare a bounded tar snapshot before creating Kubernetes resources. Keep untracked files and executable permissions. Exclude Git metadata and Peira's results, and reject links that escape the selected directory. Upload the archive to a waiting init container over Kubernetes Pod exec. The init container verifies the SHA-256 digest before extracting and releasing the worker. The worker gets a writable copy as its working directory. Record the verified archive digest with the report.

For plain commands, report a single outcome using the observed worker exit status. For `test2json`, a pinned static BusyBox helper copies stdout to the existing evidence volume while sending it to Pod logs. Capture stderr separately and record command completion. Use the existing live failure follower for diagnostics. After the worker exits, parse the saved event stream into CTRF. An invalid or unfinished stream, package build failure, or inconsistent process status is a run error. Keep complete named outcomes that arrived before an error.

Use the normal per-run report, logs, failure diagnostics and namespace cleanup. Record the supplied image and argv, observed image identity, Job and Pod identifiers, and the workspace digest when present. The startup, transfer, and execution share the run timeout. Evidence collection and teardown use their existing bounded windows.
