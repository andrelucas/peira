package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	batch "k8s.io/api/batch/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type debugTarget struct {
	debugConnection
	Session string `json:"session"`
	Socket  string `json:"socket"`
}

type attachSelector struct {
	Process string `json:"process,omitempty"`
	PID     int    `json:"pid,omitempty"`
}

func (s attachSelector) validate() error {
	if (s.Process == "") == (s.PID == 0) || s.PID < 0 || (s.Process != "" && !path.IsAbs(s.Process)) {
		return errors.New("supply either --process with an absolute executable path or --pid with a positive PID")
	}
	return nil
}

type attachReply struct {
	Connection *debugConnection `json:"connection,omitempty"`
	Error      string           `json:"error,omitempty"`
}

type attachRequest struct {
	selector attachSelector
	reply    chan attachReply
	sent     chan struct{}
}

func runAttachCLI(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("peira debug attach", flag.ContinueOnError)
	flags.SetOutput(stderr)
	session := flags.String("session", "", "path to the active debug-target.json")
	var selector attachSelector
	flags.StringVar(&selector.Process, "process", "", "exact absolute executable path inside the worker")
	flags.IntVar(&selector.PID, "pid", 0, "process ID inside the worker")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *session == "" {
		return errors.New("usage: peira debug attach --session PATH (--process PATH | --pid PID)")
	}
	if err := selector.validate(); err != nil {
		return err
	}
	data, err := os.ReadFile(*session)
	if err != nil {
		return err
	}
	var target debugTarget
	if err := json.Unmarshal(data, &target); err != nil {
		return err
	}
	if target.Event != "debug_target" || target.Socket == "" {
		return errors.New("expected a live debug-target.json descriptor")
	}
	var reply attachReply
	if err := postLocalControl(ctx, target.Socket, "attach", selector, &reply); err != nil {
		return fmt.Errorf("request live debugger: %w", err)
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	if reply.Connection == nil || reply.Connection.PodUID != target.PodUID || reply.Connection.JobUID != target.JobUID {
		return errors.New("debugger response did not match the target Job and Pod")
	}
	return json.NewEncoder(stdout).Encode(reply.Connection)
}

func (c cluster) serveLiveDebugger(ctx context.Context, namespace string, job *batch.Job, test testConfig, dir string) error {
	d := test.debug
	pod, err := c.waitDebugger(ctx, namespace, job, test, "")
	if errors.Is(err, errJobFinishedBeforeDebugReady) {
		return nil
	}
	if err != nil {
		return err
	}
	connection, err := d.connectionFor(namespace, job, pod, test, dir)
	if err != nil {
		return err
	}
	requests := make(chan attachRequest)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /attach", func(w http.ResponseWriter, r *http.Request) {
		var selector attachSelector
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&selector); err != nil {
			_ = json.NewEncoder(w).Encode(attachReply{Error: err.Error()})
			return
		}
		if err := selector.validate(); err != nil {
			_ = json.NewEncoder(w).Encode(attachReply{Error: err.Error()})
			return
		}
		request := attachRequest{selector: selector, reply: make(chan attachReply, 1), sent: make(chan struct{})}
		defer close(request.sent)
		select {
		case requests <- request:
		case <-r.Context().Done():
			return
		}
		select {
		case response := <-request.reply:
			_ = json.NewEncoder(w).Encode(response)
		case <-r.Context().Done():
		}
	})
	socket, closeControl, err := serveLocalControl(ctx, mux)
	if err != nil {
		return err
	}
	defer closeControl()
	target := debugTarget{debugConnection: connection, Socket: socket, Session: filepath.Join(connection.ArtifactDir, "debug-target.json")}
	target.Event = "debug_target"
	if err := writeJSON(target.Session, target); err != nil {
		return err
	}
	if d.events != nil {
		if err := json.NewEncoder(d.events).Encode(target); err != nil {
			return err
		}
	} else {
		d.print("DEBUG    live worker ready for attach  session=%s\n", target.Session)
	}
	close(d.active)

	for {
		select {
		case <-ctx.Done():
			return nil
		case request := <-requests:
			if d.info() != nil {
				request.reply <- attachReply{Error: "a debugger is already attached to this session"}
				continue
			}
			pid, err := c.selectDebugProcess(ctx, connection, request.selector)
			if err != nil {
				request.reply <- attachReply{Error: err.Error()}
				continue
			}
			connection.PID = pid
			stop, err := c.attachDebugger(ctx, d, &connection)
			if err != nil {
				request.reply <- attachReply{Error: err.Error()}
				select {
				case <-request.sent:
				case <-ctx.Done():
				}
				return err
			}
			defer stop()
			request.reply <- attachReply{Connection: d.info()}
		}
	}
}

func (c cluster) selectDebugProcess(ctx context.Context, target debugConnection, selector attachSelector) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pod, err := c.core.Pods(target.Namespace).Get(ctx, target.Pod, meta.GetOptions{})
	if err != nil {
		return 0, err
	}
	state := containerState(pod, target.Container)
	if pod.UID != target.PodUID || state == nil || state.Running == nil {
		return 0, errors.New("the original debug worker is no longer running")
	}
	if selector.PID != 0 {
		return selector.PID, nil
	}
	const findProcess = `for entry in /proc/[0-9]*/exe; do
    exe=$(readlink "$entry") || continue
    if [ "$exe" = "$1" ]; then
        pid=${entry#/proc/}
        printf '%s\n' "${pid%/exe}"
    fi
done`
	var stdout, stderr bytes.Buffer
	if err := c.execContainer(ctx, target.Namespace, target.Pod, target.Container, &stdout, &stderr,
		"/bin/sh", "-c", findProcess, "peira", selector.Process); err != nil {
		return 0, fmt.Errorf("look up process: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	matches := strings.Fields(stdout.String())
	if len(matches) != 1 {
		return 0, fmt.Errorf("expected one process with executable %q, found %d. Use --pid to select a process explicitly", selector.Process, len(matches))
	}
	pid, err := strconv.Atoi(matches[0])
	if err != nil || pid <= 0 {
		return 0, errors.New("process lookup returned an invalid PID")
	}
	return pid, nil
}

type debuggerOutput struct {
	mu     sync.Mutex
	file   *os.File
	marker []byte
	tail   []byte
	ready  chan struct{}
}

func (o *debuggerOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n, err := o.file.Write(p)
	if err == nil && len(o.marker) != 0 {
		data := append(o.tail, p...)
		if bytes.Contains(data, o.marker) {
			close(o.ready)
			o.marker, o.tail = nil, nil
		} else {
			o.tail = append(o.tail[:0], data[max(0, len(data)-len(o.marker)+1):]...)
		}
	}
	return n, err
}

func (c cluster) attachDebugger(ctx context.Context, d *debugSession, connection *debugConnection) (func(), error) {
	address, closeTunnel, err := c.openDebuggerTunnel(ctx, connection.Namespace, connection.Pod, d)
	if err != nil {
		return nil, err
	}
	log, err := os.CreateTemp(connection.ArtifactDir, "debugger-*.log")
	if err != nil {
		closeTunnel()
		return nil, err
	}
	connection.Address, connection.DebuggerLog = address, filepath.Base(log.Name())
	args := make([]string, len(d.profile.AttachCommand))
	replace := strings.NewReplacer("{pid}", strconv.Itoa(connection.PID), "{port}", strconv.Itoa(d.profile.Port))
	for i, argument := range d.profile.AttachCommand {
		args[i] = replace.Replace(argument)
	}
	output := &debuggerOutput{file: log, marker: []byte(d.profile.ReadyLog), ready: make(chan struct{})}
	execCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		err := c.execContainer(execCtx, connection.Namespace, connection.Pod, connection.Container, output, output, args...)
		done <- errors.Join(err, log.Close())
		close(done)
	}()
	stop := func() {
		closeTunnel()
		cancel()
		<-done
	}
	startup := time.NewTimer(d.startup)
	defer startup.Stop()
	select {
	case err := <-done:
		stop()
		return nil, fmt.Errorf("debugger exited before readiness: %v (see %s)", err, log.Name())
	case <-startup.C:
		stop()
		return nil, fmt.Errorf("debugger attach did not become ready (see %s)", log.Name())
	case <-ctx.Done():
		stop()
		return nil, ctx.Err()
	case <-output.ready:
	}
	if err := d.publishConnection(*connection); err != nil {
		stop()
		return nil, err
	}
	return stop, nil
}
