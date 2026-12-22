package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mattn/go-runewidth"
	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
)

const logWindow = 128 << 10

type viewLog struct {
	label, path string
	job         types.UID
	container   string

	mu     sync.Mutex
	tail   bytes.Buffer
	notice string
}

func (l *viewLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(b)
	l.tail.Write(b[max(0, n-logWindow):])
	if l.tail.Len() > logWindow {
		l.tail.Next(l.tail.Len() - logWindow)
	}
	return n, nil
}

// Prefer the saved log when available, including for Jobs that finished
// between Pod observations. Read only the visible source's tail.
func (l *viewLog) text() string {
	if l.path != "" {
		if f, err := os.Open(l.path); err == nil {
			defer f.Close()
			if info, err := f.Stat(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				buf := make([]byte, min(info.Size(), logWindow))
				n, _ := f.ReadAt(buf, max(0, info.Size()-logWindow))
				if n > 0 {
					return string(buf[:n])
				}
			}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.tail.Len() > 0 {
		return l.tail.String()
	}
	return l.notice
}

func (p *workProgress) addLog(l *viewLog, focus bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if focus {
		p.state.current = len(p.state.logs)
	}
	p.state.logs = append(p.state.logs, l)
}

func (p *workProgress) job(job *batch.Job, container, dir string) {
	if p == nil {
		return
	}
	p.addLog(&viewLog{
		label: "Job " + job.Name + " / " + container, path: filepath.Join(dir, job.Name+".log"),
		job: job.UID, container: container,
	}, true)
}

func (p *workProgress) watch(ctx context.Context, ns, dir string, test testConfig) {
	if len(test.Renderer) != 0 {
		p.addLog(&viewLog{label: "fixture renderer", path: filepath.Join(dir, "fixture-render.log")}, true)
	}
	if name := test.fixtureName(); name != "" {
		p.addLog(&viewLog{label: "kapp deploy", path: filepath.Join(dir, "fixture-"+name+"-deploy.log")}, true)
		p.addLog(&viewLog{label: "kapp delete", path: filepath.Join(dir, "fixture-"+name+"-delete.log")}, false)
	}
	if len(test.Driver) > 0 {
		p.addLog(&viewLog{label: "driver", path: filepath.Join(dir, "driver.log")}, false)
	}
	go p.followPods(ctx, p.client.Pods(ns))
}

// Discover fixture containers as well as workers. The viewer uses its own
// client rate limiter and never waits on a stream to finish a workload.
func (p *workProgress) followPods(ctx context.Context, pods coreclient.PodInterface) {
	seen := map[string]bool{}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		list, err := pods.List(ctx, meta.ListOptions{})
		if err == nil {
			for i := range list.Items {
				pod := &list.Items[i]
				for _, status := range pod.Status.ContainerStatuses {
					key := fmt.Sprintf("%s/%s/%d", pod.UID, status.Name, status.RestartCount)
					if seen[key] || status.Name == evidenceContainer {
						continue
					}
					source := p.containerLog(pod, status)
					if source == nil {
						continue
					}
					seen[key] = true
					go source.follow(ctx, pods, pod.Name, status.Name)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (p *workProgress) containerLog(pod *core.Pod, status core.ContainerStatus) *viewLog {
	if owner := meta.GetControllerOf(pod); owner != nil {
		for _, log := range p.snapshot().logs {
			if log.job != owner.UID || log.container != status.Name {
				continue
			}
			log.mu.Lock()
			log.notice = ""
			if waiting := status.State.Waiting; waiting != nil {
				log.notice = strings.TrimSpace(waiting.Reason + " " + waiting.Message)
				log.mu.Unlock()
				return nil
			}
			log.mu.Unlock()
			p.mu.Lock()
			if p.state.phase == "waiting for pod" && status.State.Running != nil {
				p.state.phase = "running"
			}
			p.mu.Unlock()
			return log
		}
	}
	if status.State.Waiting != nil {
		return nil
	}
	source := &viewLog{label: pod.Name + " / " + status.Name}
	p.addLog(source, false)
	return source
}

func (l *viewLog) follow(ctx context.Context, pods coreclient.PodInterface, pod, container string) {
	lines := int64(1000)
	stream, err := pods.GetLogs(pod, &core.PodLogOptions{Container: container, Follow: true, TailLines: &lines}).Stream(ctx)
	if err == nil {
		defer stream.Close()
		_, err = io.Copy(l, stream)
	}
	if err != nil && ctx.Err() == nil {
		l.mu.Lock()
		l.notice = fmt.Sprintf("Live log unavailable: %v", err)
		l.mu.Unlock()
	}
}

func logLines(text string, width int) []string {
	if text == "" {
		return nil
	}
	text = strings.TrimSuffix(text, "\n")
	var out strings.Builder
	column := 0
	for _, r := range strings.ReplaceAll(text, "\t", "    ") {
		n := runewidth.RuneWidth(r)
		if column+n > width {
			out.WriteByte('\n')
			column = 0
		}
		out.WriteRune(r)
		column += n
		if r == '\n' {
			column = 0
		}
	}
	return strings.Split(out.String(), "\n")
}
