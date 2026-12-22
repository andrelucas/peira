package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	batch "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
)

type activeCaseJob struct {
	job    *batch.Job
	done   chan struct{}
	result caseJobResult
}

type caseSession struct {
	ctx       context.Context
	cluster   cluster
	namespace string
	name      string
	dir       string
	onFailure func(*liveFailure)
	progress  *workProgress
	debug     *debugSession
	mu        sync.Mutex
	jobs      map[string]*activeCaseJob
	order     []*activeCaseJob
}

func (s *caseSession) start(request caseJobRequest) (caseJobHandle, error) {
	job, test, err := prepareCaseJob(s.namespace, s.name, request)
	if err != nil {
		return caseJobHandle{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return caseJobHandle{}, err
	}
	if _, exists := s.jobs[job.Name]; exists {
		return caseJobHandle{}, fmt.Errorf("Job %q was already started in this case", job.Name)
	}
	dir := filepath.Join(s.dir, "jobs", job.Name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return caseJobHandle{}, err
	}
	const launchAnnotation = "peira.dev/job-launch"
	if job.Annotations == nil {
		job.Annotations = map[string]string{}
	}
	launch := rand.Text()
	job.Annotations[launchAnnotation] = launch
	if s.debug != nil && job.Name == s.debug.job {
		test.debug = s.debug
		s.debug.apply(&job, test)
	}
	api := s.cluster.batch.Jobs(s.namespace)
	created, err := api.Create(s.ctx, &job, meta.CreateOptions{})
	if err != nil {
		// A lost create response must not make an already running Job invisible to the case.
		ctx, stop := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
		defer stop()
		current, lookupErr := api.Get(ctx, job.Name, meta.GetOptions{})
		if lookupErr != nil || current.Annotations[launchAnnotation] != launch {
			return caseJobHandle{}, fmt.Errorf("submit Job %q: %w", job.Name, err)
		}
		created = current
	}
	active := &activeCaseJob{job: created, done: make(chan struct{})}
	s.jobs[job.Name] = active
	s.order = append(s.order, active)
	s.progress.job(created, test.testContainer(), dir)
	go func() {
		result := s.cluster.observeJob(s.ctx, s.namespace, created, test, dir, s.onFailure)
		active.result = caseJobObservation(result, test, dir, created.Name)
		close(active.done)
	}()
	return caseJobHandle{Name: created.Name, UID: created.UID}, nil
}

func (s *caseSession) await(ctx context.Context, handle caseJobHandle) (caseJobResult, error) {
	s.mu.Lock()
	active := s.jobs[handle.Name]
	s.mu.Unlock()
	if active == nil || active.job.UID != handle.UID {
		return caseJobResult{}, fmt.Errorf("Job handle %q with UID %q does not belong to this case", handle.Name, handle.UID)
	}
	select {
	case <-active.done:
		return active.result, nil
	case <-ctx.Done():
		return caseJobResult{}, ctx.Err()
	}
}

// finish runs after the session context has been cancelled. It joins collectors
// before deleting any active Jobs so their Pods are still available for evidence.
func (s *caseSession) finish() ([]caseJobResult, error) {
	s.mu.Lock()
	jobs := s.order
	s.mu.Unlock()
	var results []caseJobResult
	var resultErr error
	var unfinished []*batch.Job
	for _, active := range jobs {
		<-active.done
		observation := active.result
		if observation.Condition == nil {
			unfinished = append(unfinished, active.job)
			if observation.Error == "" {
				observation.Error = "case ended before the Job finished"
			}
		}
		results = append(results, observation)
		if observation.Error != "" {
			resultErr = errors.Join(resultErr, fmt.Errorf("Job %s: %s", active.job.Name, observation.Error))
		}
	}
	if len(unfinished) != 0 {
		timeout := 15 * time.Second
		if s.debug != nil {
			timeout = 45 * time.Second
		}
		ctx, stop := context.WithTimeout(context.WithoutCancel(s.ctx), timeout)
		defer stop()
		stopped := make(chan error, len(unfinished))
		for _, job := range unfinished {
			go func() {
				err := s.cluster.stopCaseJob(ctx, s.namespace, job)
				if err != nil {
					err = fmt.Errorf("stop Job %q: %w", job.Name, err)
				}
				stopped <- err
			}()
		}
		for range unfinished {
			resultErr = errors.Join(resultErr, <-stopped)
		}
	}
	return results, resultErr
}

func (c cluster) stopCaseJob(ctx context.Context, namespace string, job *batch.Job) error {
	api := c.batch.Jobs(namespace)
	policy := meta.DeletePropagationForeground
	err := api.Delete(ctx, job.Name, meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &job.UID}, PropagationPolicy: &policy})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current, err := api.Get(ctx, job.Name, meta.GetOptions{})
		if apierrors.IsNotFound(err) || err == nil && current.UID != job.UID {
			return true, nil
		}
		return false, err
	})
}

func (c cluster) caseCommand(ctx context.Context, cfg config, test testConfig, namespace, dir string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = cfg.root
	cmd.Env = append(cmd.Environ(), "PEIRA_NAMESPACE="+namespace, "PEIRA_TEST_ID="+test.Name,
		"PEIRA_CONTEXT="+c.context, "PEIRA_KUBECONFIG="+c.kubeconfig, "PEIRA_CASE_DIR="+dir, "PEIRA_CASE_SOCKET=")
	return cmd
}

func (c cluster) renderCaseFixture(ctx context.Context, cfg config, test testConfig, namespace, dir string, manifest *os.File) error {
	log, err := os.Create(filepath.Join(dir, "fixture-render.log"))
	if err != nil {
		return err
	}
	cmd := c.caseCommand(ctx, cfg, test, namespace, dir, test.Renderer)
	cmd.Stdout, cmd.Stderr = manifest, log
	if err := errors.Join(cmd.Run(), log.Close()); err != nil {
		return fmt.Errorf("render fixture: %w (see %s)", err, log.Name())
	}
	info, err := manifest.Stat()
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		return errors.New("fixture renderer produced no manifests")
	}
	return nil
}

func (c cluster) runCase(ctx context.Context, cfg config, namespace string, test testConfig, dir string, onFailure func(*liveFailure)) (result jobResult) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return jobResult{err: err, blocked: true}
	}
	manifest, digest := cfg.Fixtures[test.Fixture], test.fixtureHash
	if len(test.Renderer) != 0 {
		test.progress.phase("rendering fixture")
		file, err := os.CreateTemp("", "peira-fixture-*.yaml")
		if err != nil {
			return jobResult{err: err, blocked: true}
		}
		defer os.Remove(file.Name())
		if err := errors.Join(c.renderCaseFixture(ctx, cfg, test, namespace, dir, file), file.Close()); err != nil {
			return jobResult{err: err, blocked: true}
		}
		manifest = file.Name()
		digest, err = fixtureFingerprint(manifest)
		if err != nil {
			return jobResult{err: err, blocked: true}
		}
	}
	if manifest != "" {
		test.progress.phase("deploying fixture")
		result.fixture, result.fixtureHash = test.fixtureName(), digest
		if err := c.deployFixture(ctx, namespace, result.fixture, manifest, dir, digest); err != nil {
			result.err, result.blocked = err, true
			return result
		}
	}

	sessionCtx, stop := context.WithCancel(ctx)
	defer stop()
	session := &caseSession{ctx: sessionCtx, cluster: c, namespace: namespace, name: test.Name, dir: dir,
		onFailure: onFailure, progress: test.progress, debug: test.debug, jobs: make(map[string]*activeCaseJob)}
	socket, closeServer, err := session.serve()
	if err != nil {
		result.err, result.blocked = err, true
		return result
	}
	test.progress.phase("running driver")
	reportPath := filepath.Join(dir, "case"+reportExtension(test.Report))
	result.err = c.driveCase(ctx, cfg, test, namespace, dir, socket, reportPath)
	test.progress.phase("collecting")
	stop()
	closeServer()
	result.jobs, err = session.finish()
	result.err = errors.Join(result.err, err, ctx.Err())
	result.cases, err = readCaseReport(reportPath, test.Report)
	result.err = errors.Join(result.err, err)
	return result
}

func (c cluster) driveCase(ctx context.Context, cfg config, test testConfig, namespace, dir, socket, reportPath string) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(dir, "driver.log"))
	if err != nil {
		return err
	}
	cmd := c.caseCommand(ctx, cfg, test, namespace, dir, test.Driver)
	cmd.Env = append(cmd.Env, "PEIRA_BIN="+bin, "PEIRA_CASE_SOCKET="+socket, "PEIRA_REPORT_PATH="+reportPath)
	if test.debug != nil {
		cmd.Env = append(cmd.Env, "PEIRA_DEBUG_JOB="+test.debug.job, "PEIRA_DEBUG_TIMEOUT="+test.debug.duration.String())
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := errors.Join(cmd.Run(), log.Close()); err != nil {
		return fmt.Errorf("case driver: %w (see %s)", err, log.Name())
	}
	return nil
}

func readCaseReport(path, format string) ([]testCase, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read case report: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, fileReportLimit+1))
	if err != nil {
		return nil, fmt.Errorf("read case report: %w", err)
	}
	if len(data) > fileReportLimit {
		return nil, errors.New("case report exceeds 32 MiB")
	}
	cases, err := parseCases(format, string(data))
	if err != nil {
		return cases, fmt.Errorf("case report: %w", err)
	}
	return cases, nil
}
