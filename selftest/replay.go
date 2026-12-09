package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

func runReplay(pattern string) error {
	if pattern == "" {
		return errors.New("replay self-test requires an exact selection pattern")
	}
	events, err := os.Create(filepath.Join(os.Getenv("PEIRA_EVIDENCE_DIR"), "events.jsonl"))
	if err != nil {
		return err
	}
	defer events.Close()
	cmd := exec.Command("/test2json", "-p", "peira/selftest/replay", "-t", "/replay.test", "-test.v=test2json", "-test.count=1", "-test.run="+pattern)
	cmd.Stdout, cmd.Stderr = io.MultiWriter(events, os.Stdout), os.Stderr
	cmd.Env = append(os.Environ(), "PEIRA_SELFTEST_REPLAY=1")
	runErr := cmd.Run()
	if _, err := events.Seek(0, io.SeekStart); err != nil {
		return errors.Join(runErr, err)
	}
	type testCase struct {
		Name    string    `xml:"name,attr"`
		Time    float64   `xml:"time,attr"`
		Failure *struct{} `xml:"failure,omitempty"`
		Skipped *struct{} `xml:"skipped,omitempty"`
	}
	suite := struct {
		XMLName xml.Name   `xml:"testsuite"`
		Cases   []testCase `xml:"testcase"`
	}{}
	decoder := json.NewDecoder(events)
	for {
		var event struct {
			Action, Test string
			Elapsed      float64
		}
		if err := decoder.Decode(&event); err != nil {
			if err == io.EOF {
				break
			}
			return errors.Join(runErr, err)
		}
		if event.Test == "" {
			continue
		}
		result := testCase{Name: event.Test, Time: event.Elapsed}
		switch event.Action {
		case "fail":
			result.Failure = &struct{}{}
		case "skip":
			result.Skipped = &struct{}{}
		case "pass":
		default:
			continue
		}
		suite.Cases = append(suite.Cases, result)
	}
	report, err := xml.Marshal(suite)
	if err != nil {
		return errors.Join(runErr, err)
	}
	return errors.Join(runErr, os.WriteFile(os.Getenv("PEIRA_REPORT_PATH"), report, 0600))
}
