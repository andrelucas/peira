package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
)

type debugProfile struct {
	Image         string   `yaml:"image"`
	Command       []string `yaml:"command"`
	Args          []string `yaml:"args"`
	Port          int      `yaml:"port"`
	Protocol      string   `yaml:"protocol"`
	ReadyLog      string   `yaml:"readyLog"`
	AttachCommand []string `yaml:"attachCommand"`
	Ptrace        bool     `yaml:"ptrace"`
}

func (test testConfig) debugger(name, job string, replaying, attaching bool) (string, debugProfile, error) {
	if len(test.Driver) != 0 {
		if len(job) > 63 || len(validation.IsDNS1123Subdomain(job)) != 0 {
			return "", debugProfile{}, errors.New("debugging a case requires --job with a valid Job name")
		}
	} else if job != "" {
		return "", debugProfile{}, errors.New("--job requires a case driver")
	}
	if name == "" && len(test.Debuggers) == 1 {
		for profile := range test.Debuggers {
			name = profile
		}
	}
	if name == "" && len(test.Debuggers) > 1 {
		return "", debugProfile{}, errors.New("select a configured debug profile with --debugger")
	}
	profile, ok := test.Debuggers[name]
	if !ok {
		return "", debugProfile{}, fmt.Errorf("workload %q has no debug profile %q", test.Name, name)
	}
	if replaying && profile.Image != "" {
		return "", debugProfile{}, errors.New("replay requires a debug profile that uses the original worker image")
	}
	if attaching && len(profile.AttachCommand) == 0 {
		return "", debugProfile{}, fmt.Errorf("debug profile %q has no attachCommand", name)
	}
	if !attaching && len(profile.Command) == 0 {
		return "", debugProfile{}, fmt.Errorf("debug profile %q has no launch command", name)
	}
	return name, profile, nil
}

type debugSession struct {
	profile    debugProfile
	name       string
	job        string
	localPort  int
	startup    time.Duration
	duration   time.Duration
	cancel     context.CancelCauseFunc
	attach     bool
	active     chan struct{}
	ready      chan struct{}
	connection debugConnection
	events     io.Writer
	print      func(string, ...any)
	runID      string
}

type debugConnection struct {
	jobIdentity
	Event       string `json:"event"`
	Debugger    string `json:"debugger"`
	Protocol    string `json:"protocol"`
	Address     string `json:"address,omitempty"`
	RunID       string `json:"runId"`
	Namespace   string `json:"namespace"`
	Container   string `json:"container"`
	ArtifactDir string `json:"artifactDir"`
	PID         int    `json:"pid,omitempty"`
	DebuggerLog string `json:"debuggerLog,omitempty"`
}

func (d *debugSession) start(parent context.Context) context.Context {
	ctx, cancel := context.WithCancelCause(parent)
	d.cancel = cancel
	d.active = make(chan struct{})
	d.ready = make(chan struct{})
	go func() {
		startup := time.NewTimer(d.startup)
		defer startup.Stop()
		select {
		case <-ctx.Done():
			return
		case <-startup.C:
			cancel(fmt.Errorf("debug startup: %w", context.DeadlineExceeded))
			return
		case <-d.active:
		}
		session := time.NewTimer(d.duration)
		defer session.Stop()
		select {
		case <-ctx.Done():
		case <-session.C:
			cancel(fmt.Errorf("debug session: %w", context.DeadlineExceeded))
		}
	}()
	return ctx
}

func (d *debugSession) isActive() bool {
	select {
	case <-d.active:
		return true
	default:
		return false
	}
}

func (d *debugSession) info() *debugConnection {
	select {
	case <-d.ready:
		return &d.connection
	default:
		return nil
	}
}

func (d *debugSession) apply(job *batch.Job, test testConfig) {
	worker := &job.Spec.Template.Spec.Containers[test.workerIndex(&job.Spec.Template.Spec)]
	if !d.attach {
		worker.Command = d.profile.Command
		if d.profile.Args != nil {
			worker.Args = d.profile.Args
		}
		worker.Env = append([]core.EnvVar{{Name: "PEIRA_DEBUG_PORT", Value: strconv.Itoa(d.profile.Port)}},
			slices.DeleteFunc(worker.Env, func(env core.EnvVar) bool { return env.Name == "PEIRA_DEBUG_PORT" })...)
	}
	if d.profile.Image != "" {
		worker.Image = d.profile.Image
	}
	if d.profile.Ptrace {
		if worker.SecurityContext == nil {
			worker.SecurityContext = &core.SecurityContext{}
		}
		if worker.SecurityContext.Capabilities == nil {
			worker.SecurityContext.Capabilities = &core.Capabilities{}
		}
		capabilities := worker.SecurityContext.Capabilities
		const ptrace core.Capability = "SYS_PTRACE"
		if !slices.Contains(capabilities.Add, ptrace) {
			capabilities.Add = append(capabilities.Add, ptrace)
		}
		capabilities.Drop = slices.DeleteFunc(capabilities.Drop, func(cap core.Capability) bool { return cap == ptrace })
	}
	seconds := d.startup.Seconds() + d.duration.Seconds() + 5
	if test.Evidence {
		seconds += (evidenceWindow + jobCompletionWindow).Seconds()
	}
	deadline := int64(math.Ceil(seconds))
	job.Spec.ActiveDeadlineSeconds = &deadline
}

var errJobFinishedBeforeDebugReady = errors.New("Job finished before the debugger was ready")

func (c cluster) waitDebugger(ctx context.Context, namespace string, job *batch.Job, test testConfig, marker string) (*core.Pod, error) {
	var pod *core.Pod
	container := test.testContainer()
	limit := int64(64 << 10)
	tail := int64(40)
	err := wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current, err := c.workloadPod(ctx, namespace, job)
		if err != nil {
			return false, err
		}
		if current != nil {
			if pod != nil && pod.UID != current.UID {
				return false, errors.New("debug worker Pod changed identity")
			}
			pod = current
			if state := containerState(pod, container); state != nil && state.Running != nil {
				if marker == "" {
					return true, nil
				}
				logs, err := c.core.Pods(namespace).GetLogs(pod.Name, &core.PodLogOptions{
					Container: container, TailLines: &tail, LimitBytes: &limit,
				}).DoRaw(ctx)
				if err == nil && bytes.Contains(logs, []byte(marker)) {
					return true, nil
				}
			}
		}
		condition, err := c.jobCondition(ctx, namespace, job)
		if condition != nil {
			return false, errJobFinishedBeforeDebugReady
		}
		return false, err
	})
	return pod, err
}

type debugRoundTripper struct {
	ctx  context.Context
	next http.RoundTripper
}

func (t debugRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return t.next.RoundTrip(r.WithContext(t.ctx))
}

func (c cluster) serveDebugger(ctx context.Context, namespace string, job *batch.Job, test testConfig, dir string) error {
	d := test.debug
	if d.attach {
		return c.serveLiveDebugger(ctx, namespace, job, test, dir)
	}
	pod, err := c.waitDebugger(ctx, namespace, job, test, d.profile.ReadyLog)
	if err != nil {
		return err
	}
	address, stop, err := c.openDebuggerTunnel(ctx, namespace, pod.Name, d)
	if err != nil {
		return err
	}
	defer stop()
	connection, err := d.connectionFor(namespace, job, pod, test, dir)
	if err != nil {
		return err
	}
	connection.Address = address
	if err := d.publishConnection(connection); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

func (c cluster) openDebuggerTunnel(ctx context.Context, namespace, pod string, d *debugSession) (string, func(), error) {
	ctx, stop := context.WithCancel(ctx)
	endpoint := c.core.RESTClient().Post().Namespace(namespace).Resource("pods").Name(pod).SubResource("portforward").URL()
	config := rest.CopyConfig(c.rest)
	config.Wrap(func(next http.RoundTripper) http.RoundTripper { return debugRoundTripper{ctx, next} })
	ws, err := portforward.NewSPDYOverWebsocketDialer(endpoint, config)
	if err != nil {
		stop()
		return "", nil, err
	}
	transport, upgrader, err := spdy.RoundTripperFor(config)
	if err != nil {
		stop()
		return "", nil, err
	}
	dialer := portforward.NewFallbackDialer(ws, spdy.NewDialer(upgrader, &http.Client{Transport: transport}, http.MethodPost, endpoint), func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
	ready := make(chan struct{})
	ports := []string{fmt.Sprintf("%d:%d", d.localPort, d.profile.Port)}
	forwarder, err := portforward.NewOnAddresses(dialer, []string{"127.0.0.1"}, ports, ctx.Done(), ready, io.Discard, io.Discard)
	if err != nil {
		stop()
		return "", nil, err
	}
	forwarded := make(chan error, 1)
	go func() { forwarded <- forwarder.ForwardPorts() }()
	select {
	case err := <-forwarded:
		stop()
		return "", nil, fmt.Errorf("open debugger port forward: %w", err)
	case <-ctx.Done():
		<-forwarded
		stop()
		return "", nil, ctx.Err()
	case <-ready:
	}
	closeTunnel := func() {
		stop()
		<-forwarded
	}
	bound, err := forwarder.GetPorts()
	if err != nil {
		closeTunnel()
		return "", nil, err
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(int(bound[0].Local))), closeTunnel, nil
}

func (d *debugSession) connectionFor(namespace string, job *batch.Job, pod *core.Pod, test testConfig, dir string) (debugConnection, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return debugConnection{}, err
	}
	observed := jobResult{identity: jobIdentity{Job: job.Name, JobUID: job.UID}}
	observed.observePod(pod, test.testContainer())
	return debugConnection{
		jobIdentity: observed.identity, Event: "debug_ready", Debugger: d.name, Protocol: d.profile.Protocol,
		RunID:     d.runID,
		Namespace: namespace, Container: test.testContainer(), ArtifactDir: dir,
	}, nil
}

func (d *debugSession) publishConnection(connection debugConnection) error {
	if err := writeJSON(filepath.Join(connection.ArtifactDir, "debug.json"), connection); err != nil {
		return err
	}
	if d.events != nil {
		if err := json.NewEncoder(d.events).Encode(connection); err != nil {
			return err
		}
	} else {
		d.print("DEBUG    %s %s  job=%s/%s pod=%s\n", d.profile.Protocol, connection.Address, connection.Namespace, connection.Job, connection.Pod)
	}
	d.connection = connection
	close(d.ready)
	if !d.attach {
		close(d.active)
	}
	return nil
}
