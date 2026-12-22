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
	"regexp"
	"strconv"
	"strings"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/wait"
	batchclient "k8s.io/client-go/kubernetes/typed/batch/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

type cluster struct {
	core       *coreclient.CoreV1Client
	batch      *batchclient.BatchV1Client
	rest       *rest.Config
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
	return cluster{core: coreAPI, batch: batchAPI, rest: restConfig, kubeconfig: kubeconfig, context: contextName}, nil
}

func (c cluster) newNamespace(ctx context.Context, name, runID, testName string) (*core.Namespace, error) {
	return c.core.Namespaces().Create(ctx, &core.Namespace{ObjectMeta: meta.ObjectMeta{
		Name: name,
		Labels: map[string]string{
			"app.kubernetes.io/managed-by": "peira",
			"peira.dev/run":                runID,
			"peira.dev/test":               testNameLabel(testName),
		},
		Annotations: map[string]string{"peira.dev/test": testName},
	}}, meta.CreateOptions{})
}

var invalidLabelCharacters = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func testNameLabel(name string) string {
	const separators = "-_."
	name = strings.Trim(invalidLabelCharacters.ReplaceAllString(name, "-"), separators)
	name = strings.TrimRight(name[:min(len(name), validation.LabelValueMaxLength)], separators)
	if name == "" {
		return "test"
	}
	return name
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
	if test.Evidence {
		deadline += int64((evidenceWindow + jobCompletionWindow).Seconds()) + 5
	}
	job := &batch.Job{
		ObjectMeta: meta.ObjectMeta{Name: name},
		Spec: batch.JobSpec{
			BackoffLimit:          &backoff,
			ActiveDeadlineSeconds: &deadline,
			Template:              test.jobTemplate(namespace),
		},
	}
	if test.debug != nil {
		test.debug.apply(job, test)
	}
	return c.batch.Jobs(namespace).Create(ctx, job, meta.CreateOptions{})
}

type jobResult struct {
	identity     jobIdentity
	condition    *batch.JobCondition
	cases        []testCase
	err          error
	blocked      bool
	exitCode     *int32
	termination  *core.ContainerStateTerminated
	firstFailure *liveFailure
	jobs         []caseJobResult
	fixture      string
	fixtureHash  string
}

func (c cluster) runTest(ctx context.Context, cfg config, namespace string, test testConfig, dir string, onFailure func(*liveFailure)) (result jobResult) {
	if test.Evidence || test.once != nil {
		defer func() {
			if result.err != nil || result.firstFailure != nil || summarize(result.cases).Failed > 0 {
				diagnosticCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer stop()
				result.err = errors.Join(result.err, c.saveNamespaceEvidence(diagnosticCtx, namespace, dir))
			}
		}()
	}
	if test.Fixture != "" {
		test.progress.phase("deploying fixture")
		if err := c.deployFixture(ctx, namespace, test.Fixture, cfg.Fixtures[test.Fixture], dir, test.fixtureHash); err != nil {
			return jobResult{err: err, blocked: true}
		}
	}
	test.progress.phase("starting job")
	job, err := c.startJob(ctx, namespace, "test", test, cfg.Timeout)
	if err != nil {
		return jobResult{err: fmt.Errorf("submit Job: %w", err), blocked: true}
	}
	if test.once != nil && test.once.workspace != nil {
		if pod, err := c.uploadOnceWorkspace(ctx, namespace, job, test.once.workspace); err != nil {
			result := jobResult{err: fmt.Errorf("stage workspace: %w", err), blocked: true}
			result.identity.Job, result.identity.JobUID = job.Name, job.UID
			if pod != nil {
				result.observePod(pod, test.testContainer())
			}
			return result
		}
	}
	test.progress.job(job, test.testContainer(), dir)
	return c.observeJob(ctx, namespace, job, test, dir, onFailure)
}

func (c cluster) deployFixture(ctx context.Context, namespace, name, manifest, dir, expectedHash string) error {
	if err := c.kapp(ctx, "deploy", namespace, name, manifest, dir); err != nil {
		return err
	}
	if expectedHash != "" {
		digest, err := fixtureFingerprint(manifest)
		if err != nil {
			return fmt.Errorf("check deployed fixture input: %w", err)
		}
		if digest != expectedHash {
			return errors.New("fixture input changed during deployment")
		}
	}
	return nil
}

func (c cluster) observeJob(ctx context.Context, namespace string, job *batch.Job, test testConfig, dir string, onFailure func(*liveFailure)) (result jobResult) {
	test.progress.phase("waiting for pod")
	collect := c.collectJob
	if test.Evidence {
		collect = c.collectEvidenceJob
	}
	if test.once != nil {
		collect = c.collectOnceJob
	}
	defer func() {
		result.identity.Job, result.identity.JobUID = job.Name, job.UID
		if result.identity.PodUID == "" && !test.Evidence {
			identityCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			if pod, err := c.workloadPod(identityCtx, namespace, job); err == nil && pod != nil {
				result.observePod(pod, test.testContainer())
			}
		}
		if test.replay != nil && result.identity.ImageDigest != test.replay.digest {
			result.err = errors.Join(result.err, fmt.Errorf("replay worker image digest is %q, want %q", result.identity.ImageDigest, test.replay.digest))
		}
	}()
	if debug := test.debug; debug != nil {
		debugCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := c.serveDebugger(debugCtx, namespace, job, test, dir); err != nil && debugCtx.Err() == nil {
				debug.cancel(fmt.Errorf("debugger for Job %s: %w", job.Name, err))
			}
		}()
		defer func() {
			stop()
			<-done
			if !test.caseJob && result.condition == nil {
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
				defer cancel()
				result.err = errors.Join(result.err, c.stopCaseJob(cleanupCtx, namespace, job))
			}
		}()
	}
	if test.Events != "test2json" {
		return collect(ctx, namespace, job, test, dir)
	}
	followCtx, stop := context.WithCancel(ctx)
	followed := make(chan *liveFailure, 1)
	go func() {
		failure := c.followGoFailure(followCtx, namespace, job, test.testContainer())
		if failure != nil {
			onFailure(failure)
		}
		followed <- failure
	}()
	result = collect(ctx, namespace, job, test, dir)
	stop()
	result.firstFailure = <-followed
	return result
}

func (c cluster) collectJob(ctx context.Context, namespace string, job *batch.Job, test testConfig, output string) jobResult {
	condition, waitErr := c.waitJob(ctx, namespace, job)
	test.progress.phase("collecting")
	result := jobResult{condition: condition, err: waitErr}
	retainPartial := test.caseJob || test.debug != nil
	if !test.caseJob {
		if waitErr != nil && !retainPartial {
			return result
		}
		result.err = errors.Join(result.err, jobFailure(condition))
	}
	if retainPartial {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
	}
	pod, err := c.workloadPod(ctx, namespace, job)
	if err != nil {
		result.err = errors.Join(result.err, err)
		return result
	}
	if pod == nil {
		if test.Report != "" || condition != nil && condition.Type == batch.JobComplete {
			result.err = errors.Join(result.err, errors.New("missing test Pod"))
		}
		return result
	}
	container := test.testContainer()
	result.observePod(pod, container)
	state := containerState(pod, container)
	if !retainPartial || state != nil && (state.Running != nil || state.Terminated != nil) {
		result.err = errors.Join(result.err, c.saveLogs(ctx, namespace, pod.Name, container, filepath.Join(output, job.Name+".log")))
	}
	var terminated *core.ContainerStateTerminated
	if state != nil {
		terminated = state.Terminated
	}
	if terminated == nil {
		if test.Report != "" || condition != nil && condition.Type == batch.JobComplete {
			result.err = errors.Join(result.err, errors.New("missing test container termination status"))
		}
		return result
	}
	result.exitCode = &terminated.ExitCode
	result.termination = terminated
	if !test.caseJob && terminated.ExitCode != 0 && jobFailure(condition) == nil {
		result.err = errors.Join(result.err, fmt.Errorf("test container exited %s", strconv.Itoa(int(terminated.ExitCode))))
	}
	if test.Report == "" {
		return result
	}
	if terminated.Message != "" {
		result.err = errors.Join(result.err, os.WriteFile(filepath.Join(output, job.Name+reportExtension(test.Report)), []byte(terminated.Message), 0600))
	}
	cases, err := readCases(test.Report, terminated.Message)
	result.cases, result.err = cases, errors.Join(result.err, err)
	return result
}

func (c cluster) waitJob(ctx context.Context, namespace string, job *batch.Job) (terminal *batch.JobCondition, err error) {
	err = wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		var err error
		terminal, err = c.jobCondition(ctx, namespace, job)
		return terminal != nil, err
	})
	return terminal, err
}

func (c cluster) jobCondition(ctx context.Context, namespace string, job *batch.Job) (*batch.JobCondition, error) {
	current, err := c.batch.Jobs(namespace).Get(ctx, job.Name, meta.GetOptions{})
	if err != nil {
		return nil, err
	}
	if current.UID != job.UID {
		return nil, errors.New("test Job changed identity")
	}
	for _, condition := range current.Status.Conditions {
		if condition.Status == core.ConditionTrue && (condition.Type == batch.JobComplete || condition.Type == batch.JobFailed) {
			return &condition, nil
		}
	}
	return nil, nil
}

func jobFailure(condition *batch.JobCondition) error {
	if condition != nil && condition.Type == batch.JobFailed {
		return fmt.Errorf("Job failed (%s): %s", condition.Reason, condition.Message)
	}
	return nil
}

func (c cluster) workloadPod(ctx context.Context, namespace string, job *batch.Job) (*core.Pod, error) {
	selector := "batch.kubernetes.io/controller-uid=" + string(job.UID)
	pods, err := c.core.Pods(namespace).List(ctx, meta.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, err
	}
	if len(pods.Items) == 0 {
		return nil, nil
	}
	if len(pods.Items) != 1 || !meta.IsControlledBy(&pods.Items[0], job) {
		return nil, fmt.Errorf("expected one Pod owned by Job %s, found %d", job.Name, len(pods.Items))
	}
	return &pods.Items[0], nil
}

func containerTermination(pod *core.Pod, name string) *core.ContainerStateTerminated {
	if state := containerState(pod, name); state != nil {
		return state.Terminated
	}
	return nil
}

func containerState(pod *core.Pod, name string) *core.ContainerState {
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == name {
			return &status.State
		}
	}
	return nil
}

func (c cluster) saveLogs(ctx context.Context, namespace, pod, container, path string) error {
	stream, err := c.core.Pods(namespace).GetLogs(pod, &core.PodLogOptions{Container: container}).Stream(ctx)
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
