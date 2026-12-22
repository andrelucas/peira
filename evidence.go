package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

const (
	evidenceDir         = "/peira/evidence"
	evidenceContainer   = "peira-evidence"
	evidenceImage       = "docker.io/library/busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec"
	evidenceDone        = "/tmp/peira-collected"
	evidenceWindow      = 30 * time.Second
	jobCompletionWindow = 30 * time.Second
	archiveLimit        = 128 << 20
	fileReportLimit     = 32 << 20
)

func reportExtension(format string) string {
	if format == "junit" {
		return ".xml"
	}
	return ".json"
}

func checkEvidenceStorage(pod *core.PodSpec, worker *core.Container) error {
	collector := func(container core.Container) bool { return container.Name == evidenceContainer }
	if slices.ContainsFunc(pod.Containers, collector) || slices.ContainsFunc(pod.InitContainers, collector) {
		return fmt.Errorf("evidence reserves the container name %s", evidenceContainer)
	}
	if slices.ContainsFunc(pod.Volumes, func(volume core.Volume) bool { return volume.Name == evidenceContainer }) {
		return fmt.Errorf("evidence reserves the volume name %s", evidenceContainer)
	}
	if slices.ContainsFunc(worker.VolumeMounts, func(mount core.VolumeMount) bool { return filepath.Clean(mount.MountPath) == evidenceDir }) {
		return fmt.Errorf("evidence reserves the mount path %s in the test container", evidenceDir)
	}
	return nil
}

func addEvidenceStorage(pod *core.PodSpec, testIndex int, image string) {
	limit := resource.NewQuantity(archiveLimit, resource.BinarySI)
	const volume = evidenceContainer
	pod.Volumes = append(pod.Volumes, core.Volume{Name: volume, VolumeSource: core.VolumeSource{
		EmptyDir: &core.EmptyDirVolumeSource{SizeLimit: limit},
	}})
	if pod.SecurityContext == nil {
		pod.SecurityContext = &core.PodSecurityContext{}
	}
	if pod.SecurityContext.FSGroup == nil {
		group := int64(65532)
		pod.SecurityContext.FSGroup = &group
	}
	test := &pod.Containers[testIndex]
	test.VolumeMounts = append(test.VolumeMounts, core.VolumeMount{Name: volume, MountPath: evidenceDir})
	pod.Containers = append(pod.Containers, core.Container{
		Name: evidenceContainer, Image: image,
		Command:      []string{"/bin/sh", "-ec", "until [ -f " + evidenceDone + " ]; do sleep 1; done"},
		VolumeMounts: []core.VolumeMount{{Name: volume, MountPath: evidenceDir, ReadOnly: true}},
	})
}

func (c cluster) collectEvidenceJob(ctx context.Context, namespace string, job *batch.Job, test testConfig, output string) jobResult {
	return c.collectEvidenceJobWithWindows(ctx, namespace, job, test, output, evidenceWindow, jobCompletionWindow, c.execEvidence)
}

type evidenceExec func(ctx context.Context, namespace, pod string, stdout io.Writer, command ...string) error

func (c cluster) collectEvidenceJobWithWindows(ctx context.Context, namespace string, job *batch.Job, test testConfig, output string, collectionWindow, completionWindow time.Duration, execute evidenceExec) jobResult {
	container := test.testContainer()
	var observed *core.Pod
	var terminal *batch.JobCondition
	waitErr := wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		pod, err := c.workloadPod(ctx, namespace, job)
		if err != nil {
			return false, err
		}
		if pod != nil {
			if observed != nil && pod.UID != observed.UID {
				return false, errors.New("test Pod changed identity before evidence collection")
			}
			observed = pod
			if containerTermination(pod, container) != nil || pod.Status.Phase == core.PodFailed {
				return true, nil
			}
		}
		if test.caseJob {
			terminal, err = c.jobCondition(ctx, namespace, job)
		}
		return terminal != nil, err
	})
	test.progress.phase("collecting")
	result := jobResult{condition: terminal}
	if observed != nil {
		result.observePod(observed, container)
	}
	if waitErr != nil {
		result.err = fmt.Errorf("test execution: %w", waitErr)
	}
	postTest := context.WithoutCancel(ctx)
	collectCtx, stop := context.WithTimeout(postTest, collectionWindow)
	defer stop()
	pod, err := c.workloadPod(collectCtx, namespace, job)
	if err != nil || pod == nil {
		if err == nil {
			err = errors.New("missing test Pod")
		}
		result.err = errors.Join(result.err, fmt.Errorf("evidence collection: %w", err))
		return result
	}
	if observed != nil && pod.UID != observed.UID {
		result.err = errors.Join(result.err, errors.New("evidence collection: test Pod changed identity"))
		return result
	}
	result.observePod(pod, container)
	terminated := containerTermination(pod, container)
	if terminated != nil {
		result.exitCode = &terminated.ExitCode
		result.termination = terminated
		if !test.caseJob && terminated.ExitCode != 0 {
			result.err = errors.Join(result.err, fmt.Errorf("test execution: test container exited %d", terminated.ExitCode))
		}
	} else if waitErr == nil && (!test.caseJob || test.Report != "") {
		result.err = errors.Join(result.err, errors.New("test execution: missing test container termination status"))
	}

	state := containerState(pod, container)
	var evidenceErr error
	if !test.caseJob || state != nil && (state.Running != nil || state.Terminated != nil) {
		evidenceErr = c.saveLogs(collectCtx, namespace, pod.Name, container, filepath.Join(output, job.Name+".log"))
	}
	archive := filepath.Join(output, "evidence.tar")
	if err := c.copyEvidence(collectCtx, namespace, pod, archive, execute); err != nil {
		evidenceErr = errors.Join(evidenceErr, fmt.Errorf("retrieve archive: %w", err))
	}
	if test.Report != "" {
		if data, err := archiveReport(archive, test.Report); len(data) > 0 {
			cases, parseErr := parseCases(test.Report, string(data))
			result.cases = cases
			evidenceErr = errors.Join(evidenceErr, err, parseErr, os.WriteFile(filepath.Join(output, job.Name+reportExtension(test.Report)), data, 0600))
		} else {
			evidenceErr = errors.Join(evidenceErr, err)
		}
	}
	stop()
	if evidenceErr != nil {
		result.err = errors.Join(result.err, fmt.Errorf("evidence collection: %w", evidenceErr))
	}
	if waitErr == nil && terminal == nil && terminated != nil {
		completionCtx, finish := context.WithTimeout(postTest, completionWindow)
		defer finish()
		result.condition, err = c.completeEvidenceJob(completionCtx, namespace, job, pod.Name, execute)
		if err == nil && !test.caseJob {
			err = jobFailure(result.condition)
		}
		if err != nil {
			result.err = errors.Join(result.err, fmt.Errorf("Kubernetes Job completion: %w", err))
		}
	}
	return result
}

func (c cluster) completeEvidenceJob(ctx context.Context, namespace string, job *batch.Job, pod string, execute evidenceExec) (*batch.JobCondition, error) {
	if err := execute(ctx, namespace, pod, io.Discard, "touch", evidenceDone); err != nil {
		return nil, fmt.Errorf("release evidence sidecar: %w", err)
	}
	condition, err := c.waitJob(ctx, namespace, job)
	if err != nil {
		return condition, fmt.Errorf("wait for terminal Job state: %w", err)
	}
	return condition, nil
}

func (c cluster) copyEvidence(ctx context.Context, namespace string, pod *core.Pod, path string, execute evidenceExec) error {
	// The test can end before the collector finishes pulling its image.
	err := wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current, err := c.core.Pods(namespace).Get(ctx, pod.Name, meta.GetOptions{})
		if err != nil {
			return false, err
		}
		if current.UID != pod.UID {
			return false, errors.New("test Pod changed identity")
		}
		for _, status := range current.Status.ContainerStatuses {
			if status.Name == evidenceContainer {
				if status.State.Terminated != nil {
					return false, errors.New("evidence container stopped before collection")
				}
				return status.State.Running != nil, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	limited := &archiveWriter{Writer: file, remaining: archiveLimit}
	execErr := execute(ctx, namespace, pod.Name, limited, "tar", "-cf", "-", "-C", evidenceDir, ".")
	return errors.Join(execErr, file.Close(), limited.writeError())
}

func (c cluster) execEvidence(ctx context.Context, namespace, pod string, stdout io.Writer, command ...string) error {
	var stderr bytes.Buffer
	if err := c.execContainer(ctx, namespace, pod, evidenceContainer, stdout, &stderr, command...); err != nil {
		if ctx.Err() == nil && stderr.Len() > 0 {
			return fmt.Errorf("exec %s: %w: %s", command[0], err, strings.TrimSpace(stderr.String()))
		}
		return fmt.Errorf("exec %s: %w", command[0], err)
	}
	return nil
}

func (c cluster) execContainer(ctx context.Context, namespace, pod, container string, stdout, stderr io.Writer, command ...string) error {
	return c.streamContainer(ctx, namespace, pod, container, remotecommand.StreamOptions{Stdout: stdout, Stderr: stderr}, command...)
}

func (c cluster) streamContainer(ctx context.Context, namespace, pod, container string, streams remotecommand.StreamOptions, command ...string) error {
	endpoint := c.core.RESTClient().Post().Namespace(namespace).Resource("pods").Name(pod).SubResource("exec").
		VersionedParams(&core.PodExecOptions{
			Container: container, Command: command,
			Stdin: streams.Stdin != nil, Stdout: streams.Stdout != nil, Stderr: streams.Stderr != nil,
		}, scheme.ParameterCodec).URL()
	websocket, err := remotecommand.NewWebSocketExecutor(c.rest, http.MethodGet, endpoint.String())
	if err != nil {
		return err
	}
	spdy, err := remotecommand.NewSPDYExecutor(c.rest, http.MethodPost, endpoint)
	if err != nil {
		return err
	}
	executor, err := remotecommand.NewFallbackExecutor(websocket, spdy, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
	if err != nil {
		return err
	}
	return executor.StreamWithContext(ctx, streams)
}

type archiveWriter struct {
	io.Writer
	remaining int
	mu        sync.Mutex
	err       error
}

func (w *archiveWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(p) > w.remaining {
		n, err := w.Writer.Write(p[:w.remaining])
		w.remaining -= n
		w.err = errors.Join(err, errors.New("evidence archive exceeds 128 MiB"))
		return n, w.err
	}
	n, err := w.Writer.Write(p)
	w.remaining -= n
	if n != len(p) && err == nil {
		err = io.ErrShortWrite
	}
	w.err = err
	return n, w.err
}

func (w *archiveWriter) writeError() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func archiveReport(path, format string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read evidence archive: %w", err)
	}
	defer file.Close()
	archive := tar.NewReader(file)
	wanted := "report" + reportExtension(format)
	var data []byte
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return data, fmt.Errorf("read evidence archive: %w", err)
		}
		if strings.TrimPrefix(header.Name, "./") != wanted {
			continue
		}
		if data != nil || header.Typeflag != tar.TypeReg || header.Size > fileReportLimit {
			return data, fmt.Errorf("evidence archive contains duplicate, non-regular, or oversized %s", wanted)
		}
		data, err = io.ReadAll(archive)
		if err != nil {
			return data, fmt.Errorf("read %s: %w", wanted, err)
		}
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("missing test report %s in evidence archive", wanted)
	}
	return data, nil
}

func (c cluster) saveNamespaceEvidence(ctx context.Context, namespace, output string) error {
	type podEvidence struct {
		Name   string         `json:"name"`
		UID    string         `json:"uid"`
		Status core.PodStatus `json:"status"`
	}
	pods, podsErr := c.core.Pods(namespace).List(ctx, meta.ListOptions{})
	events, eventsErr := c.core.Events(namespace).List(ctx, meta.ListOptions{})
	if eventsErr == nil {
		eventsErr = writeJSON(filepath.Join(output, "namespace-events.json"), events)
	}
	if podsErr != nil {
		return errors.Join(fmt.Errorf("collect Pod status: %w", podsErr), eventsErr)
	}
	status := make([]podEvidence, 0, len(pods.Items))
	for _, pod := range pods.Items {
		status = append(status, podEvidence{pod.Name, string(pod.UID), pod.Status})
	}
	err := errors.Join(eventsErr, writeJSON(filepath.Join(output, "namespace-pods.json"), status))
	for _, pod := range pods.Items {
		containers := append(append([]core.ContainerStatus{}, pod.Status.InitContainerStatuses...), pod.Status.ContainerStatuses...)
		for _, container := range containers {
			if container.State.Running == nil && container.State.Terminated == nil {
				continue
			}
			path := filepath.Join(output, "pod-"+pod.Name+"-"+container.Name+".log")
			err = errors.Join(err, c.saveLogs(ctx, namespace, pod.Name, container.Name, path))
		}
	}
	return err
}
