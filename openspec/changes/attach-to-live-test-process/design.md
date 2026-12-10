# Design

`peira debug --attach --workload NAME --job NAME --debugger PROFILE --json` starts the case and its target worker. Once the worker is running, Peira publishes `debug_target` and writes a private control descriptor at `debug-target.json`. The session timeout starts at this point, so the caller can wait for the behavior under investigation.

`peira debug attach --session PATH --process /path/to/test` selects the exact executable in the worker's Linux process namespace. `--pid PID` selects a specific process. The CLI sends a local request to the supervising Peira process, which checks the owned Pod UID and executes the profile's `attachCommand` inside the worker. `{pid}` and `{port}` in that command become literal argument values. Peira observes the ready marker in the debugger's output, retains that output, and returns the usual `debug_ready` connection plus its PID.

The original worker command and arguments are kept. A profile can supply a worker image with the debugger installed and can opt in to the Kubernetes `SYS_PTRACE` capability for that debug worker. Cluster policy and the image's permissions govern debugger attachment. Executable lookup uses the worker's `/proc`, `sh`, and `readlink`. A PID request goes straight to the debugger.

Allow one successful debugger attachment per attempt. The same supervisor owns the connection and fixture through test completion or cancellation. An unresolved executable can be corrected while the session is open. Attachment is optional. Job completion before or after the descriptor is published keeps the ordinary run verdict if no debugger was requested.

## Verification

On Docker Desktop, a Python parent launched a Go child that contacted the case fixture, then stalled on a test-owned gate. A request for a missing executable left the session open. Delve attached to the resolved child and exposed its blocked `main.waitForRelease` goroutine. After the gate was released, the same Job and Pod produced a passing result and the namespace was removed. A separate PID attachment was cancelled while paused and kept both the debugger log and worker log through cleanup. [Self-test fixture](../../../selftest/debug/live) · [Caller instructions](../../../README.md#attach-to-a-running-child-process)

The same live worker passed and exited zero when its gate was released without a debugger. Peira retained the Job outcome and removed the control socket and fixture namespace. A short failing worker still exited nonzero. A test with an already completed Job covers the race before descriptor publication.
