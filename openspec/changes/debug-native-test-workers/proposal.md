# Proposal

## Why

A failed test may need a source breakpoint with the same Kubernetes fixture and worker inputs. Peira can own the session, connection, and cleanup while callers use their existing debuggers.

## What Changes

- Start one selected worker stopped under a project-supplied debugger command, including a named Job in a multi-Job case.
- Forward a localhost port to the worker Pod and return connection details and workload identities in machine-readable form.
- Give fixture startup and the debug session independent deadlines. Retain normal results or available partial evidence at cleanup.

## Capabilities

### New Capabilities

- `native-debug-sessions` covers debugger launch, connection, result collection, and cleanup.

### Modified Capabilities

None.

## Impact

Peira owns Kubernetes execution, port forwarding, session identity, and cleanup. Projects supply the debugger, test image, native test arguments, and the indication that the debugger is listening. Callers attach through their native debugger or a compatible frontend.
