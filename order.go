package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

const sampleLimit = 5

type durationHistory map[string][]int64

func readDurations(path string) durationHistory {
	data, err := os.ReadFile(path)
	var history durationHistory
	if err != nil || json.Unmarshal(data, &history) != nil {
		return nil
	}
	for name, samples := range history {
		if len(samples) == 0 || len(samples) > sampleLimit || slices.Min(samples) <= 0 {
			delete(history, name)
		}
	}
	return history
}

func saveDurations(path string, observed map[string]int64) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// Concurrent runs share the history. Lock the directory while merging
	// because renaming the new file replaces the old inode.
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	history := readDurations(path)
	if history == nil {
		history = make(durationHistory)
	}
	for name, ms := range observed {
		samples := append(history[name], ms)
		history[name] = samples[max(0, len(samples)-sampleLimit):]
	}
	tmp, err := os.CreateTemp(dir, ".durations-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := errors.Join(json.NewEncoder(tmp).Encode(history), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (c completion) completeSample() bool {
	if c.result.err != nil || c.finished <= c.admitted {
		return false
	}
	counts := summarize(c.result.cases)
	return counts.Pending == 0 && counts.Other == 0 && (counts.Passed > 0 || counts.Failed > 0)
}

func orderWorkloads(tests []testConfig, order string, failFast bool, history durationHistory) {
	if order == "declared" {
		history = nil
	}
	shortest := order == "shortest" || (order == "" && failFast)
	estimates := make(map[string]int64, len(tests))
	for _, test := range tests {
		samples := slices.Clone(history[test.Name])
		if n := len(samples); n != 0 {
			slices.Sort(samples)
			lo, hi := samples[(n-1)/2], samples[n/2]
			estimates[test.Name] = lo + (hi-lo)/2
		}
	}
	// Selection already put higher priorities first. Keep exclusive workloads
	// in place so nothing jumps across a drain of the active slots.
	for len(tests) > 0 {
		if tests[0].Exclusive {
			tests = tests[1:]
			continue
		}
		end := 1
		for end < len(tests) && !tests[end].Exclusive && tests[end].Priority == tests[0].Priority {
			end++
		}
		slices.SortStableFunc(tests[:end], func(a, b testConfig) int {
			if a.retry != b.retry {
				if a.retry {
					return -1
				}
				return 1
			}
			x, y := estimates[a.Name], estimates[b.Name]
			if shortest || x == 0 || y == 0 {
				return cmp.Compare(x, y) // Unseen workloads lead either order.
			}
			return cmp.Compare(y, x)
		})
		tests = tests[end:]
	}
}
