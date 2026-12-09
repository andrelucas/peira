package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"unicode/utf8"
)

const (
	reportPath  = "/dev/termination-log"
	reportLimit = 4096
)

type testCase struct {
	Name     string         `json:"name"`
	Status   string         `json:"status"`
	Duration *int64         `json:"duration"`
	Suite    []string       `json:"suite,omitempty"`
	TestID   string         `json:"testId,omitempty"`
	Message  string         `json:"message,omitempty"`
	Trace    string         `json:"trace,omitempty"`
	Extra    map[string]any `json:"extra,omitempty"`
}

type reportSummary struct {
	Tests   int   `json:"tests"`
	Passed  int   `json:"passed"`
	Failed  int   `json:"failed"`
	Skipped int   `json:"skipped"`
	Pending int   `json:"pending"`
	Other   int   `json:"other"`
	Start   int64 `json:"start"`
	Stop    int64 `json:"stop"`
}

type reportError struct {
	Message string         `json:"message"`
	Extra   map[string]any `json:"extra,omitempty"`
}

type reportResults struct {
	Tool    reportTool     `json:"tool"`
	Summary reportSummary  `json:"summary"`
	Tests   []testCase     `json:"tests"`
	Errors  []reportError  `json:"errors,omitempty"`
	Extra   map[string]any `json:"extra,omitempty"`
}

type reportTool struct {
	Name string `json:"name"`
}

type ctrfReport struct {
	ReportFormat string        `json:"reportFormat"`
	SpecVersion  string        `json:"specVersion"`
	RunID        string        `json:"runId,omitempty"`
	Results      reportResults `json:"results"`
}

func summarize(cases []testCase) reportSummary {
	counts := reportSummary{Tests: len(cases)}
	for _, test := range cases {
		switch test.Status {
		case "passed":
			counts.Passed++
		case "failed":
			counts.Failed++
		case "skipped":
			counts.Skipped++
		case "pending":
			counts.Pending++
		default:
			counts.Other++
		}
	}
	return counts
}

func readCases(format, message string) ([]testCase, error) {
	if len(message) >= reportLimit {
		return nil, errors.New("termination message is truncated or oversized")
	}
	return parseCases(format, message)
}

func parseCases(format, message string) ([]testCase, error) {
	if strings.TrimSpace(message) == "" {
		return nil, errors.New("missing test report")
	}
	if !utf8.ValidString(message) {
		return nil, errors.New("test report is invalid UTF-8")
	}
	var cases []testCase
	var err error
	switch format {
	case "junit":
		cases, err = readJUnit(message)
	case "ctrf":
		cases, err = readCTRF(message)
	default:
		return nil, fmt.Errorf("unknown report format %q", format)
	}
	if err != nil {
		return cases, err
	}
	if len(cases) == 0 {
		return nil, errors.New("test report contains no cases")
	}
	for _, test := range cases {
		if strings.TrimSpace(test.Name) == "" || test.Duration == nil || *test.Duration < 0 {
			return nil, errors.New("test report contains a case with an invalid name or duration")
		}
	}
	return cases, nil
}

func readCTRF(message string) ([]testCase, error) {
	var report ctrfReport
	if err := json.Unmarshal([]byte(message), &report); err != nil {
		return nil, fmt.Errorf("read CTRF: %w", err)
	}
	if report.ReportFormat != "CTRF" || report.SpecVersion != "0.2.0" && report.SpecVersion != "0.3.0" {
		return nil, errors.New("expected a CTRF 0.2.0 or 0.3.0 report")
	}
	for _, test := range report.Results.Tests {
		switch test.Status {
		case "passed", "failed", "skipped", "pending", "other":
		default:
			return nil, fmt.Errorf("unknown CTRF result status %q", test.Status)
		}
	}
	counts := summarize(report.Results.Tests)
	summary := report.Results.Summary
	counts.Start, counts.Stop = summary.Start, summary.Stop
	if counts != summary || summary.Start < 0 || summary.Stop < summary.Start || report.Results.Tool.Name == "" {
		return nil, errors.New("CTRF summary or producer is invalid")
	}
	var reportedErrors error
	for _, entry := range report.Results.Errors {
		reportedErrors = errors.Join(reportedErrors, fmt.Errorf("CTRF run error: %s", entry.Message))
	}
	return report.Results.Tests, reportedErrors
}

type junitSuite struct {
	XMLName  xml.Name
	Name     string       `xml:"name,attr"`
	Tests    *int         `xml:"tests,attr"`
	Failures *int         `xml:"failures,attr"`
	Errors   *int         `xml:"errors,attr"`
	Cases    []junitCase  `xml:"testcase"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitCase struct {
	Name      string        `xml:"name,attr"`
	ClassName string        `xml:"classname,attr"`
	Seconds   float64       `xml:"time,attr"`
	Failure   *junitProblem `xml:"failure"`
	Error     *junitProblem `xml:"error"`
	Skipped   *junitProblem `xml:"skipped"`
}

type junitProblem struct {
	Message string `xml:"message,attr"`
	Trace   string `xml:",chardata"`
}

func readJUnit(message string) ([]testCase, error) {
	decoder := xml.NewDecoder(strings.NewReader(message))
	var suite junitSuite
	if err := decoder.Decode(&suite); err != nil {
		return nil, fmt.Errorf("read JUnit: %w", err)
	}
	if suite.XMLName.Local != "testsuite" && suite.XMLName.Local != "testsuites" {
		return nil, errors.New("expected a JUnit testsuite or testsuites element")
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if whitespace, ok := token.(xml.CharData); err != nil || !ok || len(bytes.TrimSpace(whitespace)) > 0 {
			return nil, errors.New("unexpected data after JUnit report")
		}
	}
	return junitCases(suite, nil)
}

func junitCases(suite junitSuite, parents []string) ([]testCase, error) {
	hierarchy := append([]string{}, parents...)
	if suite.Name != "" {
		hierarchy = append(hierarchy, suite.Name)
	}
	var cases []testCase
	for _, input := range suite.Cases {
		milliseconds := math.Round(input.Seconds * 1000)
		if math.IsNaN(milliseconds) || milliseconds < 0 || milliseconds >= math.MaxInt64 {
			return nil, fmt.Errorf("invalid JUnit duration for %q", input.Name)
		}
		duration := int64(milliseconds)
		test := testCase{Name: input.Name, Suite: hierarchy, Status: "passed", Duration: &duration}
		if input.ClassName != "" && (len(hierarchy) == 0 || hierarchy[len(hierarchy)-1] != input.ClassName) {
			test.Suite = append(append([]string{}, hierarchy...), input.ClassName)
		}
		problem := input.Failure
		if problem == nil {
			problem = input.Error
		}
		switch {
		case problem != nil:
			test.Status, test.Message, test.Trace = "failed", problem.Message, problem.Trace
		case input.Skipped != nil:
			test.Status, test.Message = "skipped", input.Skipped.Message
		}
		cases = append(cases, test)
	}
	for _, child := range suite.Suites {
		nested, err := junitCases(child, hierarchy)
		if err != nil {
			return nil, err
		}
		cases = append(cases, nested...)
	}
	if suite.Tests != nil && *suite.Tests != len(cases) {
		return nil, fmt.Errorf("JUnit declared %d cases but contains %d", *suite.Tests, len(cases))
	}
	declaredFailures := 0
	for _, count := range []*int{suite.Failures, suite.Errors} {
		if count != nil {
			if *count < 0 || *count > len(cases) {
				return nil, errors.New("invalid JUnit failure count")
			}
			declaredFailures += *count
		}
	}
	actualFailures := summarize(cases).Failed
	if declaredFailures > actualFailures || suite.Failures != nil && suite.Errors != nil && declaredFailures != actualFailures {
		return nil, errors.New("JUnit failure counts disagree with case outcomes")
	}
	return cases, nil
}

func writeJSON(path string, value any) error {
	contents, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(contents, '\n'), 0600)
}
