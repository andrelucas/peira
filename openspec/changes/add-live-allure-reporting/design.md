# Design

Peira's scheduler receives collected workload outcomes before it joins namespace cleanup. Publish the normalized cases and any collection error there. Use the case driver's completed report for a multi-Job case. Intermediate case Jobs may contribute evidence to that report.

`peira run --allure-live` starts `allure watch` on `127.0.0.1` using a free port by default. Pass a nonzero `--allure-port` to Allure so callers can set up port forwarding in advance. Allure prints its URL and owns serving and refreshing the page. Start both Allure commands in the run directory with an explicit input directory. The watcher ingests existing files too so outcomes produced during startup are visible. The tested CLI version is Allure Report 3.34.1.

Publish native Allure result files atomically. Use the normalized Peira test ID as Allure's test case ID. Preserve the test name, suite, status, and assertion details. Use the observed result collection time to date per-test history. Anchor the reported test duration to collection when placing cases on Allure's timeline. Record execution problems as Allure global errors.

After writing the final CTRF report, stop the watcher and use `allure generate` with the Awesome plugin's single-file option. Print the absolute path to `allure-report/index.html` so the caller can open it directly. An Allure failure is a separate command error. The Kubernetes run can finish collecting and cleaning up before Peira returns it.

Keep `allure-history.jsonl` in the parent of the per-run directories so Allure can compare runs in that results directory. The watcher reads the history without appending. During final rendering, lock the history file's companion lock file, copy the history, and let Allure append to that copy. When copying older entries without test timestamps, use their saved run timestamps. Publish the updated file with a rename. A failed render leaves the previous history intact. Allure uses the supplied test case identity across builds, and the current run records only the outcomes it collected.
