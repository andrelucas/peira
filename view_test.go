package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

func testView(t *testing.T) (*runView, tcell.SimulationScreen) {
	t.Helper()
	screen := tcell.NewSimulationScreen("UTF-8")
	v, err := initView(screen, "local", []testConfig{{Name: "first"}, {Name: "second"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.close)
	screen.SetSize(80, 20)
	return v, screen
}

func frame(s tcell.SimulationScreen) string {
	cells, w, _ := s.GetContents()
	var text strings.Builder
	for i, c := range cells {
		if i%w == 0 {
			text.WriteByte('\n')
		}
		if len(c.Runes) > 0 {
			text.WriteRune(c.Runes[0])
		}
	}
	return text.String()
}

func TestRunView(t *testing.T) {
	v, screen := testView(t)
	p := v.rows[0]
	p.phase("deploying fixture")
	start := p.snapshot().started
	v.render(start.Add(75 * time.Second))
	for _, want := range []string{"deploying fixture", "01:15", "1 queued", "1 active"} {
		if !strings.Contains(frame(screen), want) {
			t.Fatalf("missing %s: %s", want, frame(screen))
		}
	}
	p.result("PASS", nil, true)
	v.key(tcell.KeyTab)
	v.render(start.Add(80 * time.Second))
	if got := frame(screen); !strings.Contains(got, "PASS · cleanup") || !strings.Contains(got, "1 active") || v.selected != 1 {
		t.Fatal(got)
	}
	p.finished(nil)
	v.render(start.Add(90 * time.Second))
	endTime := elapsed(start, p.snapshot().stopped, time.Time{})
	if got := frame(screen); !strings.Contains(got, "1/2 done") || !strings.Contains(got, endTime) {
		t.Fatal(got)
	}
	v.key(tcell.KeyEnter)
	screen.SetSize(18, 4)
	v.render(time.Now())
	if !strings.Contains(frame(screen), "enlarge") {
		t.Fatal(frame(screen))
	}
}

func TestViewFailureDuringCleanup(t *testing.T) {
	v, screen := testView(t)
	for _, row := range v.rows {
		row.phase("running")
	}
	v.rows[0].diagnostic("failed assertion")
	v.render(time.Now())
	if got := frame(screen); !strings.Contains(got, "live failure") || !strings.Contains(got, "failed assertion") {
		t.Fatal(got)
	}
	for _, row := range v.rows {
		row.result("FAIL", nil, true)
	}
	v.render(time.Now())
	if got := frame(screen); !strings.Contains(got, "2 failed") || !strings.Contains(got, "2 active") || !strings.Contains(got, "FAIL · cleanup") {
		t.Fatal(got)
	}
	v.rows[0].finished(nil)
	v.render(time.Now())
	if got := frame(screen); !strings.Contains(got, "2 failed") || !strings.Contains(got, "1 active") {
		t.Fatal(got)
	}
}

func TestRunViewCancel(t *testing.T) {
	v, screen := testView(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	v.start(cancel)
	screen.InjectKey(tcell.KeyCtrlC, 0, 0)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("Ctrl+C did not cancel")
	}
	v.close()
	if v.screen != nil {
		t.Fatal("screen still open")
	}
}

func TestViewCLI(t *testing.T) {
	for _, check := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "--help"}, "-ui"},
		{[]string{"clean", "--help"}, "Usage: peira clean"},
	} {
		var output bytes.Buffer
		if err := runCLI(t.Context(), check.args, t.TempDir(), &output, &output); err != nil || !strings.Contains(output.String(), check.want) {
			t.Fatal(output.String(), err)
		}
	}
	if _, err := openView(io.Discard, cluster{}, nil); err == nil {
		t.Fatal("opened terminal on redirected output")
	}
}
