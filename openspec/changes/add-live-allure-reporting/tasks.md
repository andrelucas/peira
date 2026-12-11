# Tasks

## 1. Live reporting

- [x] 1.1 Wire the opt-in Allure watcher and final renderer into the CLI.
- [x] 1.2 Publish collected outcomes and execution errors as atomic Allure files.
- [x] 1.3 Add `--allure-port` and verify that the live viewer serves HTTP on the requested loopback port.

## 2. Verification

- [x] 2.1 Document the live command and verify results appear while another workload is still running.
- [x] 2.2 Verify final rendering, failure and cancellation handling, and the ordinary run path.
- [x] 2.3 Open a single-file report directly in a browser after the live viewer stops.

## 3. Run history

- [x] 3.1 Wire Allure's shared history into the live viewer and final report.
- [x] 3.2 Verify comparison across builds and selections, plus concurrent updates and failed rendering.
- [x] 3.3 Date test history entries and verify the final HTML displays dates for new and existing history.
