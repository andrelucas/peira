package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 1 {
		switch args[0] {
		case "prepare-pod":
			return os.WriteFile("/setup/marker", []byte("prepared by init"), 0600)
		case "pod-peer":
			fmt.Println("peer container output")
			return nil
		case "case-fixture":
			return serveCaseFixture()
		case "case-seed", "case-read", "case-overlap":
			return runCaseWorker(args[0])
		}
	}
	if len(args) == 1 && args[0] == "serve" {
		marker, err := os.ReadFile("/fixture/marker")
		if err != nil {
			return err
		}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "healthy") })
		mux.HandleFunc("GET /marker", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, strings.TrimSpace(string(marker)), " ", os.Getenv("POD_NAMESPACE"))
		})
		return http.ListenAndServe(":8080", mux)
	}
	if len(args) != 2 {
		return errors.New("expected a self-test name and report format")
	}
	if args[0] == "replay" {
		return runReplay(args[1])
	}
	start := time.Now()
	name := os.Getenv("PEIRA_TEST_ID")
	if name == "" {
		return errors.New("PEIRA_TEST_ID is required")
	}
	names := []string{name}
	var checkErr error
	switch args[0] {
	case "large-report", "partial-evidence":
		count, action := 260, "pass"
		if args[0] == "partial-evidence" {
			count, action = 1, "run"
		}
		names = make([]string, count)
		for i := range names {
			names[i] = fmt.Sprintf("TestEvidence/case-%03d", i+1)
		}
		if err := writeEvidence(names, action); err != nil {
			return err
		}
		if args[0] == "partial-evidence" {
			time.Sleep(time.Minute)
			return errors.New("expected execution to time out before writing a report")
		}
	case "live-failure":
		checkErr = check(args[0])
		name = "TestFeedback/fails-first"
		names[0] = name
		if err := emitFailure(name, checkErr.Error()); err != nil {
			return err
		}
		time.Sleep(8 * time.Second)
	default:
		checkErr = check(args[0])
	}
	end := time.Now()
	report, err := format(args[1], names, start, end, checkErr)
	if err != nil {
		return err
	}
	if err := os.WriteFile(os.Getenv("PEIRA_REPORT_PATH"), report, 0600); err != nil {
		return err
	}
	if checkErr != nil {
		fmt.Fprintln(os.Stderr, checkErr)
	}
	if args[0] == "failure" || args[0] == "live-failure" {
		return nil
	}
	return checkErr
}

func check(name string) error {
	var want string
	switch name {
	case "health":
		want = "healthy"
	case "marker":
		want = "peira-ready " + os.Getenv("PEIRA_NAMESPACE")
	case "failure", "live-failure":
		return errors.New("intentional self-test failure")
	case "pod-template":
		marker, err := os.ReadFile("/setup/marker")
		if err != nil {
			return err
		}
		if string(marker) != "prepared by init" {
			return fmt.Errorf("unexpected init container marker %q", marker)
		}
		for key, want := range map[string]string{
			"POD_TEMPLATE_VALUE": "pod-" + os.Getenv("PEIRA_NAMESPACE"),
			"POD_CPU_MILLICORES": "25",
			"POD_TEMPLATE_LABEL": "configured",
		} {
			if value := os.Getenv(key); value != want {
				return fmt.Errorf("%s is %q, want %q", key, value, want)
			}
		}
		fmt.Println("Pod init, environment, label, and resource request verified")
		return nil
	default:
		return fmt.Errorf("unknown self-test %q", name)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Get("http://fixture:8080/" + name)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK || string(data) != want {
		return fmt.Errorf("fixture returned %d %q, want 200 %q", res.StatusCode, data, want)
	}
	return nil
}

func writeEvidence(names []string, action string) error {
	dir := os.Getenv("PEIRA_EVIDENCE_DIR")
	if dir == "" {
		return errors.New("PEIRA_EVIDENCE_DIR is required")
	}
	diagnostics := filepath.Join(dir, "diagnostics")
	if err := os.Mkdir(diagnostics, 0700); err != nil {
		return err
	}
	const message = "evidence written before the test exits\n"
	if err := os.WriteFile(filepath.Join(diagnostics, "detail.txt"), []byte(message), 0600); err != nil {
		return err
	}
	file, err := os.Create(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(file)
	for _, name := range names {
		if err := encoder.Encode(map[string]string{"Action": action, "Package": "peira/selftest", "Test": name}); err != nil {
			return errors.Join(err, file.Close())
		}
	}
	fmt.Print(message)
	return file.Close()
}

func emitFailure(name, assertion string) error {
	type event struct {
		Action  string
		Package string
		Test    string
		Output  string `json:",omitempty"`
	}
	encoder := json.NewEncoder(os.Stdout)
	if err := encoder.Encode(event{Action: "output", Package: "peira/selftest", Test: name, Output: assertion + "\n"}); err != nil {
		return err
	}
	return encoder.Encode(event{Action: "fail", Package: "peira/selftest", Test: name})
}

func format(kind string, names []string, start, end time.Time, checkErr error) ([]byte, error) {
	if kind == "junit" {
		type failure struct {
			Message string `xml:"message,attr"`
		}
		type junitCase struct {
			Name    string   `xml:"name,attr"`
			Seconds float64  `xml:"time,attr"`
			Failure *failure `xml:"failure,omitempty"`
		}
		suite := struct {
			XMLName xml.Name    `xml:"testsuite"`
			Name    string      `xml:"name,attr"`
			Tests   int         `xml:"tests,attr"`
			Cases   []junitCase `xml:"testcase"`
		}{Name: "peira-selftest", Tests: len(names)}
		for _, name := range names {
			result := junitCase{Name: name, Seconds: end.Sub(start).Seconds()}
			if checkErr != nil {
				result.Failure = &failure{checkErr.Error()}
			}
			suite.Cases = append(suite.Cases, result)
		}
		return xml.Marshal(suite)
	}
	if kind != "ctrf" {
		return nil, fmt.Errorf("unknown report format %q", kind)
	}
	count := int64(len(names))
	summary := map[string]int64{
		"tests": count, "passed": count, "failed": 0, "skipped": 0, "pending": 0, "other": 0,
		"start": start.UnixMilli(), "stop": end.UnixMilli(),
	}
	if checkErr != nil {
		summary["passed"], summary["failed"] = 0, count
	}
	tests := make([]map[string]any, 0, len(names))
	for _, name := range names {
		test := map[string]any{"name": name, "status": "passed", "duration": end.Sub(start).Milliseconds()}
		if checkErr != nil {
			test["status"], test["message"] = "failed", checkErr.Error()
		}
		tests = append(tests, test)
	}
	return json.Marshal(map[string]any{
		"reportFormat": "CTRF", "specVersion": "0.3.0", "results": map[string]any{
			"tool": map[string]string{"name": "peira-selftest"}, "summary": summary, "tests": tests,
		},
	})
}
