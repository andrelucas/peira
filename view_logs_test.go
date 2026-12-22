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
