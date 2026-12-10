package main

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Get("http://fixture:8080/health")
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("fixture health returned %d", res.StatusCode)
	}
	fmt.Println("stalled worker waiting for release")
	waitForRelease()
	return os.WriteFile(os.Getenv("PEIRA_REPORT_PATH"), []byte(`<testsuite><testcase name="stalled worker resumed"/></testsuite>`), 0600)
}

func waitForRelease() {
	release := make(chan struct{})
	go func() {
		for {
			if _, err := os.Stat("/tmp/peira-release"); err == nil {
				close(release)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
	<-release
}
