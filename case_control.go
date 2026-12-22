package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"k8s.io/apimachinery/pkg/types"
)

type caseReply struct {
	Handle *caseJobHandle `json:"handle,omitempty"`
	Result *caseJobResult `json:"result,omitempty"`
	Error  string         `json:"error,omitempty"`
}

func (s *caseSession) serve() (string, func(), error) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /start", func(w http.ResponseWriter, r *http.Request) {
		var request caseJobRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&request); err != nil {
			writeCaseReply(w, caseReply{}, err)
			return
		}
		handle, err := s.start(request)
		writeCaseReply(w, caseReply{Handle: &handle}, err)
	})
	mux.HandleFunc("POST /await", func(w http.ResponseWriter, r *http.Request) {
		var handle caseJobHandle
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&handle); err != nil {
			writeCaseReply(w, caseReply{}, err)
			return
		}
		result, err := s.await(r.Context(), handle)
		writeCaseReply(w, caseReply{Result: &result}, err)
	})
	return serveLocalControl(s.ctx, mux)
}

func serveLocalControl(ctx context.Context, handler http.Handler) (string, func(), error) {
	// Unix sockets have short paths on macOS. MkdirTemp keeps the socket private.
	dir, err := os.MkdirTemp("/tmp", "peira-control-")
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "control.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	return path, func() {
		_ = server.Close()
		<-done
		_ = os.RemoveAll(dir)
	}, nil
}

func writeCaseReply(w http.ResponseWriter, reply caseReply, err error) {
	if err != nil {
		reply = caseReply{Error: err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

func runJobCLI(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 || isHelp(args[0]) {
		fmt.Fprint(stdout, jobHelp)
		return nil
	}
	var request any
	switch args[0] {
	case "start":
		var start caseJobRequest
		flags := flag.NewFlagSet("peira job start", flag.ContinueOnError)
		flags.StringVar(&start.Container, "container", "", "container to observe")
		flags.StringVar(&start.Report, "report", "", "optional junit or ctrf report")
		flags.BoolVar(&start.Evidence, "evidence", false, "collect files in PEIRA_EVIDENCE_DIR")
		flags.StringVar(&start.Events, "events", "", "optional test2json live output")
		if err := parseCLIFlags(flags, args[1:], stdout, jobStartHelp); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("usage: peira job start [options] < manifest.yaml")
		}
		const manifestLimit = 2 << 20
		manifest, err := io.ReadAll(io.LimitReader(stdin, manifestLimit+1))
		if err != nil {
			return err
		}
		if len(manifest) > manifestLimit {
			return errors.New("Job manifest exceeds 2 MiB")
		}
		start.Manifest = manifest
		request = start
	case "await":
		if len(args) == 2 && isHelp(args[1]) {
			fmt.Fprint(stdout, jobAwaitHelp)
			return nil
		}
		if len(args) != 3 || args[1] == "" || args[2] == "" {
			return errors.New("usage: peira job await NAME UID")
		}
		request = caseJobHandle{Name: args[1], UID: types.UID(args[2])}
	default:
		return fmt.Errorf("unknown job command %q. Run 'peira job -h' for details", args[0])
	}
	socket := os.Getenv("PEIRA_CASE_SOCKET")
	if socket == "" {
		return errors.New("peira job requires an active case driver")
	}
	var reply caseReply
	if err := postLocalControl(ctx, socket, args[0], request, &reply); err != nil {
		return err
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	encoder := json.NewEncoder(stdout)
	if args[0] == "start" && reply.Handle != nil {
		return encoder.Encode(reply.Handle)
	}
	if args[0] == "await" && reply.Result != nil {
		return encoder.Encode(reply.Result)
	}
	return errors.New("case driver received an incomplete response")
}

func postLocalControl(ctx context.Context, socket, operation string, request, reply any) error {
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://peira/"+operation, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	dialer := net.Dialer{}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport}).Do(httpRequest)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return json.NewDecoder(response.Body).Decode(reply)
}
