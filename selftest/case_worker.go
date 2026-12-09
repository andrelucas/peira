package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func serveCaseFixture() error {
	const handlePath = "/state/handle"
	endpoint, err := os.ReadFile("/case-config/endpoint")
	if err != nil {
		return err
	}
	namespace := os.Getenv("POD_NAMESPACE")
	if string(endpoint) != "http://case-fixture."+namespace+":8080" {
		return fmt.Errorf("rendered fixture endpoint is %q in namespace %s", endpoint, namespace)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pod", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, os.Getenv("POD_UID")) })
	mux.HandleFunc("POST /seed", func(w http.ResponseWriter, _ *http.Request) {
		handle := rand.Text()
		if err := os.WriteFile(handlePath, []byte(handle), 0600); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, handle)
	})
	mux.HandleFunc("GET /read", func(w http.ResponseWriter, req *http.Request) {
		data, err := os.ReadFile(handlePath)
		if err != nil || string(data) != req.URL.Query().Get("handle") {
			http.Error(w, "original handle missing", http.StatusConflict)
			return
		}
		fmt.Fprint(w, namespace)
	})
	return http.ListenAndServe(":8080", mux)
}

func runCaseWorker(mode string) error {
	endpoint, err := os.ReadFile("/case-config/endpoint")
	if err != nil {
		return err
	}
	namespace := os.Getenv("CASE_NAMESPACE")
	if string(endpoint) != "http://case-fixture."+namespace+":8080" || os.Getenv("WORKER_ACCOUNT") != "case-worker" {
		return fmt.Errorf("runtime worker config did not reach %s", namespace)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	call := func(method, path string) (string, error) {
		req, err := http.NewRequest(method, string(endpoint)+path, nil)
		if err != nil {
			return "", err
		}
		res, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			return "", fmt.Errorf("fixture returned %d: %s", res.StatusCode, data)
		}
		return string(data), err
	}
	if mode == "case-seed" {
		handle, err := call(http.MethodPost, "/seed")
		if err != nil {
			return err
		}
		fmt.Println(handle)
		return nil
	}
	if mode == "case-overlap" {
		previous := os.Getenv("PREVIOUS_POD_UID")
		fmt.Println("waiting for replacement of", previous)
		for {
			if current, err := call(http.MethodGet, "/pod"); err == nil && current != "" && current != previous {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	result, err := call(http.MethodGet, "/read?handle="+url.QueryEscape(os.Getenv("OLD_HANDLE")))
	if err != nil {
		return err
	}
	if result != namespace {
		return fmt.Errorf("handle resolved in %q, want %q", result, namespace)
	}
	const message = "original handle resolved after replacement\n"
	fmt.Print(message)
	if dir := os.Getenv("PEIRA_EVIDENCE_DIR"); strings.TrimSpace(dir) != "" {
		return os.WriteFile(filepath.Join(dir, "continuity.txt"), []byte(message), 0600)
	}
	return nil
}
