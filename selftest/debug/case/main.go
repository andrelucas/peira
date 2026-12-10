package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	image := "peira-debugtest:v2"
	worker := `command: [/usr/local/bin/native-rust]
      args: [rust_worker, --exact]`
	if len(os.Args) == 2 && os.Args[1] == "live" {
		image = "peira-live-debugtest:v1"
		worker = `command: [python3, /usr/local/bin/parent.py]`
	}
	if err := runJob("prepare", image, `command: [/bin/echo, fixture ready]`); err != nil {
		return err
	}
	if err := runJob("worker", image, worker, "--report", "junit"); err != nil {
		return err
	}
	return os.WriteFile(os.Getenv("PEIRA_REPORT_PATH"), []byte(`<testsuite><testcase name="native worker completed"/></testsuite>`), 0600)
}

func runJob(name, image, container string, flags ...string) error {
	manifest := fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: %s
spec:
  containers:
    - name: worker
      image: %s
      %s
`, name, image, container)
	command := exec.Command(os.Getenv("PEIRA_BIN"), append([]string{"job", "start"}, flags...)...)
	command.Stdin = strings.NewReader(manifest)
	var handle struct{ Name, UID string }
	if err := readOutput(command, &handle); err != nil {
		return err
	}
	var result struct {
		JobUID, Status, Error string
		ExitCode              *int32
		Tests                 []struct{ Status string }
	}
	if err := readOutput(exec.Command(os.Getenv("PEIRA_BIN"), "job", "await", handle.Name, handle.UID), &result); err != nil {
		return err
	}
	if result.JobUID != handle.UID || result.Status != "complete" || result.Error != "" || result.ExitCode == nil || *result.ExitCode != 0 {
		return fmt.Errorf("Job %q did not complete successfully: %+v", name, result)
	}
	if len(flags) != 0 && (len(result.Tests) != 1 || result.Tests[0].Status != "passed") {
		return fmt.Errorf("Job %q did not report a passing test: %+v", name, result.Tests)
	}
	return nil
}

func readOutput(command *exec.Cmd, value any) error {
	var stderr bytes.Buffer
	command.Stderr = &stderr
	data, err := command.Output()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", command.Args[1], err, stderr.String())
	}
	return json.Unmarshal(data, value)
}
