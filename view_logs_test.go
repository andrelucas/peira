package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
)

func TestViewRepaintAfterScroll(t *testing.T) {
	v, screen := testView(t)
	source := &viewLog{label: "Job test / worker"}
	source.Write([]byte("a log line longer than the source and workload heading\n"))
	v.rows[0].addLog(source, true)
	v.render(v.started)
	want := frame(screen)
	// A newline from another writer scrolls the terminal underneath tcell.
	// The log moves into the heading and the key guide moves into the log.
	cells, width, _ := screen.GetContents()
	for range 3 {
		copy(cells, cells[width:])
		clear(cells[len(cells)-width:])
		v.render(v.started)
		if got := frame(screen); got != want {
			t.Fatalf("stale text after terminal scroll: %s", got)
		}
	}
}

func TestViewLogScroll(t *testing.T) {
	v, s := testView(t)
	p := v.rows[0]
	p.phase("running driver")
	l := &viewLog{label: "Job overlap"}
	p.addLog(l, true)
	io.WriteString(l, strings.Repeat("x", logWindow+50))
	for i := 0; i < 40; i++ {
		fmt.Fprintln(l, "line", i)
	}
	if len(l.text()) != logWindow {
		t.Fatal("unexpected log tail size")
	}
	v.render(time.Now())
	if !strings.Contains(frame(s), "line 39") {
		t.Fatal(frame(s))
	}
	v.key(tcell.KeyTab)
	v.key(tcell.KeyPgUp)
	v.render(time.Now())
	before := frame(s)
	if strings.Contains(before, "line 39") || !strings.Contains(before, "Paused") {
		t.Fatal(before)
	}
	io.WriteString(l, "more output\n")
	p.addLog(&viewLog{label: "Job read"}, true)
	v.render(time.Now())
	after := frame(s)
	_, oldText, found := strings.Cut(before, "Job overlap")
	_, newText, stillSelected := strings.Cut(after, "Job overlap")
	if !found || !stillSelected || oldText != newText {
		t.Fatal(after)
	}
	v.key(tcell.KeyEnd)
	v.render(time.Now())
	if !strings.Contains(frame(s), "more output") {
		t.Fatal(frame(s))
	}
	v.key(tcell.KeyRight)
	v.render(time.Now())
	if !strings.Contains(frame(s), "Job read") {
		t.Fatal(frame(s))
	}
}

func TestViewLogScrollbar(t *testing.T) {
	v, screen := testView(t)
	log := &viewLog{label: "worker"}
	for i := 1; i <= 36; i++ {
		fmt.Fprintf(log, "record %02d\n", i)
	}
	v.rows[0].addLog(log, true)
	v.rows[0].addLog(&viewLog{label: "fixture"}, false)
	check := func(bar string) {
		t.Helper()
		v.render(time.Now())
		for i, want := range []rune(bar) {
			r, _, _, _ := screen.GetContent(79, 7+i)
			if r != want {
				t.Fatalf("want log scrollbar %s: %s", bar, frame(screen))
			}
		}
	}
	check("││││││││████")
	v.key(tcell.KeyTab)
	v.key(tcell.KeyPgUp)
	check("││││████││││")
	v.key(tcell.KeyHome)
	check("████││││││││")
	v.key(tcell.KeyPgDn)
	check("││││████││││")
	v.key(tcell.KeyEnd)
	check("││││││││████")
	v.key(tcell.KeyRight)
	check(strings.Repeat(" ", 12))
}

func TestViewPaneFocus(t *testing.T) {
	v, screen := testView(t)
	log := &viewLog{label: "worker"}
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(log, "record %02d\n", i)
	}
	v.rows[0].addLog(log, true)
	check := func(focus, present, absent string) {
		t.Helper()
		v.render(time.Now())
		got := frame(screen)
		if !strings.Contains(got, "› "+focus) || !strings.Contains(got, present) || strings.Contains(got, absent) {
			t.Fatalf("want focus on %s with %q and without %q: %s", focus, present, absent, got)
		}
	}
	check("Workloads", "record 25", "record 13")
	v.key(tcell.KeyTab)
	v.key(tcell.KeyUp)
	check("Logs", "record 13", "record 25")
	fmt.Fprintln(log, "record 26")
	v.key(tcell.KeyBacktab)
	check("Workloads", "record 13", "record 26")
	v.key(tcell.KeyEnter)
	screen.SetSize(80, 24)
	check("Logs", "record 13", "second")
	v.key(tcell.KeyTab)
	screen.SetSize(80, 20)
	check("Workloads", "record 13", "record 25")
	v.key(tcell.KeyTab)
	v.key(tcell.KeyDown)
	check("Logs", "record 26", "Paused")
	v.key(tcell.KeyEscape)
	v.key(tcell.KeyEnter)
	check("Logs", "record 26", "second")
	v.key(tcell.KeyHome)
	check("Logs", "record 01", "record 26")
	v.key(tcell.KeyTab)
	check("Workloads", "record 01", "record 26")
	v.key(tcell.KeyDown)
	check("Workloads", "No log output", "Paused")
}

func TestViewLiveWorker(t *testing.T) {
	// Keep the stream open so the message must arrive before Job completion.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/ns/pods":
			owned := true
			pod := core.Pod{ObjectMeta: meta.ObjectMeta{Name: "worker-pod", UID: "pod1", OwnerReferences: []meta.OwnerReference{{UID: "job1", Controller: &owned}}},
				Status: core.PodStatus{ContainerStatuses: []core.ContainerStatus{{Name: "worker", State: core.ContainerState{Running: &core.ContainerStateRunning{}}}}}}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(core.PodList{Items: []core.Pod{pod}})
		case "/api/v1/namespaces/ns/pods/worker-pod/log":
			if r.URL.Query().Get("container") != "worker" || r.URL.Query().Get("follow") != "true" {
				t.Errorf("wrong log request %s", r.URL)
			}
			fmt.Fprintln(w, "waiting for replacement")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client, err := coreclient.NewForConfig(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	p := &workProgress{client: client}
	dir := t.TempDir()
	p.phase("waiting for pod")
	p.job(&batch.Job{ObjectMeta: meta.ObjectMeta{UID: "job1", Name: "overlap"}}, "worker", dir)
	source := p.snapshot().logs[0]
	owned := true
	pod := &core.Pod{ObjectMeta: meta.ObjectMeta{OwnerReferences: []meta.OwnerReference{{UID: "job1", Controller: &owned}}}}
	waiting := core.ContainerStatus{Name: "worker", State: core.ContainerState{Waiting: &core.ContainerStateWaiting{Reason: "ContainerCreating"}}}
	if log := p.containerLog(pod, waiting); log != nil || source.text() != "ContainerCreating" {
		t.Fatal("missing worker startup status")
	}
	p.watch(ctx, "ns", dir, testConfig{})
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(source.text(), "waiting for replacement") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if source.label != "Job overlap / worker" || source.text() != "waiting for replacement\n" || p.snapshot().phase != "running" {
		t.Fatalf("live %s: %q", source.label, source.text())
	}
	if err := os.WriteFile(filepath.Join(dir, "overlap.log"), []byte("saved outcome"), 0600); err != nil {
		t.Fatal(err)
	}
	if source.text() != "saved outcome" {
		t.Fatal(source.text())
	}
}
