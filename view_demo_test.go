//go:build uidemo

package main

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

// TestUIDemo runs the real terminal view with in-memory workloads until Ctrl+C.
func TestUIDemo(t *testing.T) {
	checks := []string{"health", "read-marker-after-replacing-the-fixture-and-reconnecting", "copy", "verify-response-headers"}
	tests := make([]testConfig, 83)
	for i := range tests {
		tests[i].Name = fmt.Sprintf("shard-%02d/%s", i/len(checks)+1, checks[i%len(checks)])
	}
	screen, err := tcell.NewScreen()
	if err != nil {
		t.Fatal(err)
	}
	v, err := initView(screen, "UI demo · simulated", tests)
	if err != nil {
		t.Fatal(err)
	}
	defer v.close()

	var live []func(int)
	for i, row := range v.rows {
		if i%7 == 6 {
			continue // queued
		}
		row.phase("running")
		row.state.started = v.started.Add(-time.Duration(i+1) * time.Second)
		worker := &viewLog{label: "Job worker / test"}
		fixture := &viewLog{label: "fixture / http"}
		row.addLog(worker, true)
		row.addLog(fixture, false)
		emit := func(n int) {
			fmt.Fprintf(worker, "%03d  %s  checking record %d\n", n, tests[i].Name, n)
			fmt.Fprintf(fixture, "%03d  GET /%s/records/%d  200 OK\n", n, tests[i].Name, n)
		}
		for n := 1; n <= 120; n++ {
			emit(n)
		}
		switch i % 7 {
		case 1:
			row.result("PASS", nil, false)
		case 3:
			fmt.Fprintf(fixture, "121  GET /%s/records/121  503 Service Unavailable\n", tests[i].Name)
			fmt.Fprintln(worker, "121  request failed with status 503")
			row.result("FAIL", fmt.Errorf("record 121: expected 200, got 503"), false)
		case 4:
			row.result("PASS", nil, true)
		default:
			live = append(live, emit)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	v.start(cancel)
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for n := 121; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for _, emit := range live {
				emit(n)
			}
		}
	}
}
