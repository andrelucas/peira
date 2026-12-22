package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

type runOutput struct {
	dir       string
	temporary bool
}

func startRun(output string, flags *flag.FlagSet) (runOutput, error) {
	temporary := true
	resuming := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "output" {
			temporary = false
		}
		if f.Name == "resume" {
			resuming = true
		}
	})
	// Resume needs the previous attempt's files. Both attempts remain
	// eligible for normal cleanup on the next fresh run.
	if temporary && !resuming {
		if err := cleanResults(output); err != nil {
			return runOutput{}, err
		}
	}
	if err := os.MkdirAll(output, 0700); err != nil {
		return runOutput{}, err
	}
	dir, err := os.MkdirTemp(output, "run-")
	return runOutput{dir, temporary}, err
}

const temporaryFiles = ".peira-temporary"

var workloadPath = regexp.MustCompile(`^test-[0-9]+(/|$)`)

// Publish the list last. Concurrent runs, custom output and older results
// never become eligible for cleanup just because a directory name matches.
func (r runOutput) writeReport(report ctrfReport) error {
	if err := writeJSON(filepath.Join(r.dir, "report.json"), report); err != nil || !r.temporary {
		return err
	}
	var files []string
	err := fs.WalkDir(os.DirFS(r.dir), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if workloadPath.MatchString(path) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil || len(files) == 0 {
		return err
	}
	list := filepath.Join(r.dir, temporaryFiles)
	if err := writeJSON(list+".tmp", files); err != nil {
		return err
	}
	return os.Rename(list+".tmp", list)
}

func cleanResults(output string) error {
	entries, err := os.ReadDir(output)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "run-") {
			continue
		}
		err := cleanRun(filepath.Join(output, entry.Name()))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func cleanRun(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	data, err := root.ReadFile(temporaryFiles)
	if err != nil {
		return err
	}
	var files []string
	if err := json.Unmarshal(data, &files); err != nil {
		return err
	}
	// Children precede parents. Leave directories containing later additions.
	for _, path := range slices.Backward(files) {
		if !fs.ValidPath(path) || !workloadPath.MatchString(path) {
			continue
		}
		name, err := filepath.Localize(path)
		if err != nil {
			return err
		}
		if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
	}
	return root.Remove(temporaryFiles)
}
