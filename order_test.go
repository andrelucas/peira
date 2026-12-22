package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestDurationHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "durations.json")
	if err := os.WriteFile(path, []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(readDurations(path)) != 0 {
		t.Fatal("used a broken history")
	}
	for _, n := range []int64{25, 15, 16, 1200, 17, 18} {
		if err := saveDurations(path, map[string]int64{"a": n, "b": 20}); err != nil {
			t.Fatal(err)
		}
	}
	history := readDurations(path)
	tests := []testConfig{{Name: "a"}, {Name: "b"}}
	orderWorkloads(tests, "", false, history)
	if tests[0].Name != "b" || !slices.Equal(history["a"], []int64{15, 16, 1200, 17, 18}) {
		t.Fatalf("wrong estimate or sample order: %s first, %v", tests[0].Name, history)
	}
}

func TestDurationConcurrentUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "results", "durations.json")
	var jobs sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d"} {
		jobs.Go(func() {
			if err := saveDurations(path, map[string]int64{name: 100}); err != nil {
				t.Error(err)
			}
		})
	}
	jobs.Wait()
	if history := readDurations(path); len(history) != 4 {
		t.Fatalf("lost concurrent samples: %v", history)
	}
}

func TestDurationEligibility(t *testing.T) {
	for _, tc := range []struct {
		statuses string
		want     bool
	}{
		{"passed", true}, {"failed", true}, {"passed skipped", true},
		{"", false}, {"skipped", false}, {"failed pending", false}, {"other", false},
	} {
		event := completion{admitted: 1, finished: 10}
		for _, status := range strings.Fields(tc.statuses) {
			event.result.cases = append(event.result.cases, testCase{Status: status})
		}
		if got := event.completeSample(); got != tc.want {
			t.Errorf("sample for %q = %v", tc.statuses, got)
		}
		event.result.err = io.ErrUnexpectedEOF
		if event.completeSample() {
			t.Errorf("accepted failed collection for %q", tc.statuses)
		}
	}
}

func TestRunOrder(t *testing.T) {
	history := durationHistory{"medium": {30}, "fast": {10}, "slow": {80}}
	for _, tc := range []struct {
		order    string
		failFast bool
		want     string
	}{
		{"", false, "slow medium fast"},
		{"", true, "fast medium slow"},
		{"longest", true, "slow medium fast"},
		{"shortest", false, "fast medium slow"},
		{"declared", true, "medium slow fast"},
		{"declared", false, "medium slow fast"},
	} {
		tests := []testConfig{{Name: "medium"}, {Name: "slow"}, {Name: "fast"}}
		orderWorkloads(tests, tc.order, tc.failFast, history)
		v, err := initView(tcell.NewSimulationScreen("UTF-8"), "test", tests)
		if err != nil {
			t.Fatal(err)
		}
		for i, name := range strings.Fields(tc.want) {
			if tests[i].Name != name || v.rows[i].snapshot().name != name {
				t.Errorf("%+v: position %d has %q", tc, i, tests[i].Name)
			}
		}
		v.close()
	}
	for _, value := range []string{"random", ""} {
		err := runCLI(t.Context(), []string{"run", "--order=" + value}, t.TempDir(), io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "longest") {
			t.Fatalf("order %q: %v", value, err)
		}
	}
}

func TestOrderConstraints(t *testing.T) {
	cfg := config{Tests: []testConfig{
		{Name: "a"}, {Name: "high", Priority: 1}, {Name: "new"}, {Name: "b"}, {Name: "c"},
		{Name: "solo", Exclusive: true, Driver: []string{"driver"}}, {Name: "d"}, {Name: "e"},
	}}
	history := durationHistory{"a": {2}, "high": {1}, "b": {8}, "c": {8}, "solo": {1}, "d": {3}, "e": {100}}
	for _, tc := range []struct {
		mode    string
		history durationHistory
		want    string
	}{
		{"longest", history, "high new b c a solo e d"},
		{"shortest", history, "high new a b c solo d e"},
		{"longest", nil, "high a new b c solo d e"},
		{"declared", history, "high a new b c solo d e"},
	} {
		tests, err := selectTests(cfg, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		orderWorkloads(tests, tc.mode, false, tc.history)
		var got []string
		for _, test := range tests {
			got = append(got, test.Name)
		}
		if !slices.Equal(got, strings.Fields(tc.want)) {
			t.Errorf("%s: got %v, want %s", tc.mode, got, tc.want)
		}
	}
}
