package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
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
	start := time.Now()
	checkErr := check(args[0])
	name := os.Getenv("PEIRA_TEST_ID")
	if name == "" {
		return errors.New("PEIRA_TEST_ID is required")
	}
	end := time.Now()
	report, err := format(args[1], name, start, end, checkErr)
	if err != nil {
		return err
	}
	if err := os.WriteFile(os.Getenv("PEIRA_REPORT_PATH"), report, 0600); err != nil {
		return err
	}
	if checkErr != nil {
		fmt.Fprintln(os.Stderr, checkErr)
	}
	if args[0] == "failure" {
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
	case "failure":
		return errors.New("intentional self-test failure")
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

func format(kind, name string, start, end time.Time, checkErr error) ([]byte, error) {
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
			XMLName xml.Name  `xml:"testsuite"`
			Name    string    `xml:"name,attr"`
			Tests   int       `xml:"tests,attr"`
			Case    junitCase `xml:"testcase"`
		}{Name: "peira-selftest", Tests: 1, Case: junitCase{Name: name, Seconds: end.Sub(start).Seconds()}}
		if checkErr != nil {
			suite.Case.Failure = &failure{checkErr.Error()}
		}
		return xml.Marshal(suite)
	}
	if kind != "ctrf" {
		return nil, fmt.Errorf("unknown report format %q", kind)
	}
	summary := map[string]int64{
		"tests": 1, "passed": 1, "failed": 0, "skipped": 0, "pending": 0, "other": 0,
		"start": start.UnixMilli(), "stop": end.UnixMilli(),
	}
	test := map[string]any{"name": name, "status": "passed", "duration": end.Sub(start).Milliseconds()}
	if checkErr != nil {
		summary["passed"], summary["failed"] = 0, 1
		test["status"], test["message"] = "failed", checkErr.Error()
	}
	return json.Marshal(map[string]any{
		"reportFormat": "CTRF", "specVersion": "0.3.0", "results": map[string]any{
			"tool": map[string]string{"name": "peira-selftest"}, "summary": summary, "tests": []any{test},
		},
	})
}
