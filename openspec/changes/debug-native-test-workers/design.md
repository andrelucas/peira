# Design

Use `peira debug --workload NAME` for one configured workload. Add `--job NAME` for a multi-Job case. The optional `--root` uses the existing inventory interface. Native harness arguments come from the project.

The workload's named `debug` profiles declare `command`, optional `args` and `image`, `port`, `protocol`, and a `readyLog` marker. The caller selects a profile with `--debugger`. Peira uses the sole profile by default. Peira changes the selected worker's launch fields, supplies `PEIRA_DEBUG_PORT`, and sets its Job deadline. An omitted `args` retains the worker's original args. The project supplies the debugging binary, symbols, and a debugger server that starts the test stopped. The marker should be emitted after it listens. Reading a log marker avoids consuming a single-client debugger connection.

Peira uses kubeconfig to forward a local loopback port to the owned Pod. It allocates the port by default and honors an explicit `--local-port`. It writes `debug.json` in the Job artifact directory and emits a `debug_ready` event containing the endpoint, protocol, and identities. `--json` emits debugger events on stdout and sends regular progress to stderr. Callers attach with an existing client such as GDB or LLDB.

The configured test timeout bounds startup. Once ready, `--session-timeout` bounds the debug attempt. Peira budgets the selected Job for both windows. Other Jobs keep their own deadlines. The project controls deadlines inside the test binary or driver. Replay requires the same worker image, so a debug profile with a separate image uses a fresh selection.

The existing collectors handle normal reports and available partial evidence. Closing the attempt closes the tunnel, accounts for the Jobs, and reclaims the namespace once. The acceptance checks use C++ and Rust binaries under `lldb-server`, one as a standalone workload and one in a multi-Job case.

## Verification

On Docker Desktop, LLDB reached source breakpoints in both native binaries, read `value = 41`, and continued to passing reports. The C++ run used a fixed local port and the Rust case used an allocated port. A cancellation while paused retained the debugger identity and worker log. All three namespaces were removed. [Self-tests](../../../README.md#self-tests)
