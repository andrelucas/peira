package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

type liveFailure struct {
	Package  string `json:"package,omitempty"`
	Test     string `json:"test"`
	Output   string `json:"output,omitempty"`
	Job      string `json:"job"`
	JobUID   string `json:"jobUid"`
	Pod      string `json:"pod"`
	PodUID   string `json:"podUid"`
	Observed int64  `json:"observed"`
}

func firstGoFailure(input io.Reader) *liveFailure {
	type testIdentity struct{ Package, Test string }
	output := map[testIdentity]string{}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var event struct {
			testIdentity
			Action string
			Output string
		}
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil || event.Test == "" {
			continue
		}
		switch event.Action {
		case "output":
			output[event.testIdentity] = appendGoOutput(output[event.testIdentity], event.Output)
		case "pass", "skip":
			delete(output, event.testIdentity)
		case "fail":
			return &liveFailure{Package: event.Package, Test: event.Test, Output: output[event.testIdentity]}
		}
	}
	return nil
}

func appendGoOutput(previous, output string) string {
	const outputLimit = 16 * 1024
	text := previous + output
	if len(text) > outputLimit {
		return "[earlier output omitted]\n" + strings.ToValidUTF8(text[len(text)-outputLimit:], "�")
	}
	return text
}

func (c cluster) followGoFailure(ctx context.Context, namespace string, job *batch.Job, container string) *liveFailure {
	var failure *liveFailure
	pods := c.core.Pods(namespace)
	selector := "batch.kubernetes.io/controller-uid=" + string(job.UID)
	_ = wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		list, err := pods.List(ctx, meta.ListOptions{LabelSelector: selector})
		if err != nil || len(list.Items) != 1 || !meta.IsControlledBy(&list.Items[0], job) {
			return false, nil
		}
		pod := list.Items[0]
		stream, err := pods.GetLogs(pod.Name, &core.PodLogOptions{Container: container, Follow: true}).Stream(ctx)
		if err != nil {
			return false, nil
		}
		failure = firstGoFailure(stream)
		stream.Close()
		if failure == nil {
			return false, nil
		}
		failure.Job, failure.JobUID = job.Name, string(job.UID)
		failure.Pod, failure.PodUID = pod.Name, string(pod.UID)
		failure.Observed = time.Now().UnixMilli()
		return true, nil
	})
	return failure
}
