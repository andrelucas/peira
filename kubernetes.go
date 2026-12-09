package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	batchclient "k8s.io/client-go/kubernetes/typed/batch/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/tools/clientcmd"
)

type cluster struct {
	core       *coreclient.CoreV1Client
	batch      *batchclient.BatchV1Client
	kubeconfig string
	context    string
}

func openCluster(kubeconfig, contextName string) (cluster, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = kubeconfig
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: contextName})
	raw, err := loader.RawConfig()
	if err != nil {
		return cluster{}, err
	}
	if contextName == "" {
		contextName = raw.CurrentContext
	}
	if contextName == "" {
		return cluster{}, errors.New("kubeconfig has no selected context")
	}
	restConfig, err := loader.ClientConfig()
	if err != nil {
		return cluster{}, err
	}
	coreAPI, err := coreclient.NewForConfig(restConfig)
	if err != nil {
		return cluster{}, err
	}
	batchAPI, err := batchclient.NewForConfig(restConfig)
	if err != nil {
		return cluster{}, err
	}
	return cluster{core: coreAPI, batch: batchAPI, kubeconfig: kubeconfig, context: contextName}, nil
}

func (c cluster) newNamespace(ctx context.Context, name, runID string) (*core.Namespace, error) {
	return c.core.Namespaces().Create(ctx, &core.Namespace{ObjectMeta: meta.ObjectMeta{
		Name:   name,
		Labels: map[string]string{"app.kubernetes.io/managed-by": "peira", "peira.dev/run": runID},
	}}, meta.CreateOptions{})
}

func (c cluster) kapp(ctx context.Context, operation, namespace, name, manifest, output string) error {
	args := []string{operation, "--app", name, "--namespace", namespace, "--kubeconfig-context", c.context,
		"--yes", "--tty=false"}
	if c.kubeconfig != "" {
		args = append(args, "--kubeconfig", c.kubeconfig)
	}
	if operation == "deploy" {
		args = append(args, "--file", manifest, "--into-ns", namespace, "--allow-cluster=false", "--allow-all-ns=false", "--allow-ns", namespace)
	}
	logPath := filepath.Join(output, "fixture-"+name+"-"+operation+".log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "kapp", args...)
	for _, env := range os.Environ() {
		if !strings.HasPrefix(env, "KAPP_KUBECONFIG_YAML=") && !strings.HasPrefix(env, "KAPP_KUBECONFIG=") {
			cmd.Env = append(cmd.Env, env)
		}
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := errors.Join(cmd.Run(), log.Close()); err != nil {
		return fmt.Errorf("kapp %s %s: %w (see %s)", operation, name, err, logPath)
	}
	return nil
}

func (c cluster) cleanup(ctx context.Context, namespace *core.Namespace, fixture, output string) error {
	api := c.core.Namespaces()
	current, err := api.Get(ctx, namespace.Name, meta.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.UID != namespace.UID {
		return fmt.Errorf("namespace %s changed identity before cleanup", namespace.Name)
	}
	var cleanupErr error
	if fixture != "" {
		appCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		cleanupErr = c.kapp(appCtx, "delete", namespace.Name, fixture, "", output)
		cancel()
	}
	if err := api.Delete(ctx, namespace.Name, meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &namespace.UID}}); err != nil && !apierrors.IsNotFound(err) {
		return errors.Join(cleanupErr, err)
	}
	err = wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
		ns, err := api.Get(ctx, namespace.Name, meta.GetOptions{})
		if apierrors.IsNotFound(err) || err == nil && ns.UID != namespace.UID {
			return true, nil
		}
		return false, err
	})
	return errors.Join(cleanupErr, err)
}

func (c cluster) startJob(ctx context.Context, namespace, name string, test testConfig, timeout time.Duration) (*batch.Job, error) {
	var backoff int32
	deadline := int64(math.Ceil(timeout.Seconds()))
	if until, ok := ctx.Deadline(); ok {
		deadline = min(deadline, max(1, int64(math.Ceil(time.Until(until).Seconds()))))
	}
	var automount bool
	return c.batch.Jobs(namespace).Create(ctx, &batch.Job{
		ObjectMeta: meta.ObjectMeta{Name: name},
		Spec: batch.JobSpec{
			BackoffLimit:          &backoff,
			ActiveDeadlineSeconds: &deadline,
			Template: core.PodTemplateSpec{Spec: core.PodSpec{
				RestartPolicy:                core.RestartPolicyNever,
				AutomountServiceAccountToken: &automount,
				Containers: []core.Container{{
					Name: "test", Image: test.Image, Command: test.Command,
					TerminationMessagePath:   reportPath,
					TerminationMessagePolicy: core.TerminationMessageReadFile,
					Env: []core.EnvVar{{Name: "PEIRA_TEST_ID", Value: test.Name},
						{Name: "PEIRA_NAMESPACE", Value: namespace},
						{Name: "PEIRA_REPORT_PATH", Value: reportPath}},
				}},
			}},
		},
	}, meta.CreateOptions{})
}

type jobResult struct {
	cases    []testCase
	err      error
	blocked  bool
	exitCode *int32
}

func (c cluster) runTest(ctx context.Context, cfg config, namespace string, test testConfig, dir string) jobResult {
	if test.Fixture != "" {
		if err := c.kapp(ctx, "deploy", namespace, test.Fixture, cfg.Fixtures[test.Fixture], dir); err != nil {
			return jobResult{err: err, blocked: true}
		}
	}
	job, err := c.startJob(ctx, namespace, "test", test, cfg.Timeout)
	if err != nil {
		return jobResult{err: fmt.Errorf("submit Job: %w", err), blocked: true}
	}
	return c.collectJob(ctx, namespace, job, test.Report, dir)
}

func (c cluster) collectJob(ctx context.Context, namespace string, job *batch.Job, format, output string) jobResult {
	var result jobResult
	var failed error
	err := wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current, err := c.batch.Jobs(namespace).Get(ctx, job.Name, meta.GetOptions{})
		if err != nil {
			return false, err
		}
		if current.UID != job.UID {
			return false, errors.New("test Job changed identity")
		}
		for _, condition := range current.Status.Conditions {
			if condition.Status != core.ConditionTrue {
				continue
			}
			switch condition.Type {
			case batch.JobComplete:
				return true, nil
			case batch.JobFailed:
				failed = fmt.Errorf("Job failed (%s): %s", condition.Reason, condition.Message)
				return true, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return jobResult{err: err}
	}
	selector := "batch.kubernetes.io/controller-uid=" + string(job.UID)
	pods, err := c.core.Pods(namespace).List(ctx, meta.ListOptions{LabelSelector: selector})
	if err != nil {
		return jobResult{err: errors.Join(failed, err)}
	}
	if len(pods.Items) != 1 || !meta.IsControlledBy(&pods.Items[0], job) {
		return jobResult{err: errors.Join(failed, fmt.Errorf("expected one Pod owned by Job %s, found %d", job.Name, len(pods.Items)))}
	}
	pod := pods.Items[0]
	result.err = errors.Join(failed, c.saveLogs(ctx, namespace, pod.Name, filepath.Join(output, job.Name+".log")))
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != "test" || status.State.Terminated == nil {
			continue
		}
		terminated := status.State.Terminated
		result.exitCode = &terminated.ExitCode
		if terminated.ExitCode != 0 && failed == nil {
			result.err = errors.Join(result.err, fmt.Errorf("test container exited %s", strconv.Itoa(int(terminated.ExitCode))))
		}
		if terminated.Message != "" {
			suffix := ".json"
			if format == "junit" {
				suffix = ".xml"
			}
			result.err = errors.Join(result.err, os.WriteFile(filepath.Join(output, job.Name+suffix), []byte(terminated.Message), 0600))
		}
		cases, err := readCases(format, terminated.Message)
		result.cases, result.err = cases, errors.Join(result.err, err)
		return result
	}
	result.err = errors.Join(result.err, errors.New("missing test container termination status"))
	return result
}

func (c cluster) saveLogs(ctx context.Context, namespace, pod, path string) error {
	stream, err := c.core.Pods(namespace).GetLogs(pod, &core.PodLogOptions{Container: "test"}).Stream(ctx)
	if err != nil {
		return fmt.Errorf("collect logs: %w", err)
	}
	defer stream.Close()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, stream)
	return errors.Join(err, file.Close())
}
