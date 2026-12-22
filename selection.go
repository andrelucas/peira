package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

type testSelection struct {
	Roots        []string `json:"roots"`
	BinarySHA256 string   `json:"binarySha256"`
}

func (test *testConfig) loadSelection(root, requested string) error {
	if test.Inventory == "" {
		if requested != "" {
			return errors.New("root selection requires an inventory")
		}
		return nil
	}
	data, err := os.ReadFile(filepath.Join(root, test.Inventory))
	if err != nil {
		return err
	}
	var selection testSelection
	if err := json.Unmarshal(data, &selection); err != nil {
		return err
	}
	if !sha256Hex.MatchString(selection.BinarySHA256) || len(selection.Roots) == 0 {
		return errors.New("inventory requires a nonempty roots list and a lowercase hexadecimal binarySha256")
	}
	seen := make(map[string]bool, len(selection.Roots))
	for _, name := range selection.Roots {
		if name == "" || strings.Contains(name, "/") || strings.IndexFunc(name, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) >= 0 || seen[name] {
			return fmt.Errorf("inventory has an invalid or duplicate root %q", name)
		}
		seen[name] = true
	}
	if requested != "" {
		if !seen[requested] {
			return fmt.Errorf("root %q is absent from the inventory", requested)
		}
		selection.Roots = []string{requested}
	}
	test.selection = &selection
	return nil
}

func (selection testSelection) env() []core.EnvVar {
	roots, _ := json.Marshal(selection.Roots)
	quoted := make([]string, len(selection.Roots))
	for i, name := range selection.Roots {
		quoted[i] = regexp.QuoteMeta(name)
	}
	return []core.EnvVar{
		{Name: "PEIRA_ROOTS", Value: strings.ReplaceAll(string(roots), "$", "$$")},
		{Name: "PEIRA_TEST_RUN", Value: "^(" + strings.Join(quoted, "|") + ")$"},
	}
}

func (test testConfig) templateFingerprint() (string, error) {
	test.selection, test.replay = nil, nil
	data, err := json.Marshal(struct {
		Template       core.PodTemplateSpec
		Report, Events string
	}{test.jobTemplate(""), test.Report, test.Events})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func fileFingerprint(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func fixtureFingerprint(path string) (string, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.Mode().IsRegular() {
		return fileFingerprint(path)
	}
	hash := sha256.New()
	fmt.Fprintln(hash, "directory")
	err = filepath.WalkDir(path, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := os.Stat(name)
		if err != nil {
			return err
		}
		if info.IsDir() && entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("fixture input %q is not a regular file", name)
		}
		relative, err := filepath.Rel(path, name)
		if err != nil {
			return err
		}
		digest, err := fileFingerprint(name)
		if err != nil {
			return err
		}
		fmt.Fprintf(hash, "%q %s\n", filepath.ToSlash(relative), digest)
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

type jobIdentity struct {
	Job         string    `json:"job,omitempty"`
	JobUID      types.UID `json:"jobUid,omitempty"`
	Pod         string    `json:"pod,omitempty"`
	PodUID      types.UID `json:"podUid,omitempty"`
	ImageID     string    `json:"imageId,omitempty"`
	ImageDigest string    `json:"imageDigest,omitempty"`
}

func (result *jobResult) observePod(pod *core.Pod, container string) {
	result.identity.Pod, result.identity.PodUID = pod.Name, pod.UID
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == container {
			result.identity.ImageID = status.ImageID
			result.identity.ImageDigest = imageDigest(status.ImageID)
			break
		}
	}
}

func runtimeImageRef(imageID string) string {
	if _, ref, ok := strings.Cut(imageID, "://"); ok {
		return ref
	}
	return imageID
}

func imageDigest(ref string) string {
	ref = runtimeImageRef(ref)
	if _, digest, ok := strings.Cut(ref, "@"); ok {
		ref = digest
	}
	if digest, ok := strings.CutPrefix(ref, "sha256:"); ok && sha256Hex.MatchString(digest) {
		return ref
	}
	return ""
}

type replayPlan struct {
	runID  string
	image  string
	digest string
}

func (test *testConfig) loadReplay(path, requested string) error {
	if test.selection == nil {
		return errors.New("replay requires a test inventory")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var report struct {
		RunID   string `json:"runId"`
		Results struct {
			Tool  reportTool `json:"tool"`
			Extra struct {
				Workloads []workloadResult `json:"workloads"`
			} `json:"extra"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return err
	}
	if report.RunID == "" || report.Results.Tool.Name != "peira" {
		return errors.New("expected an earlier Peira report")
	}
	index := slices.IndexFunc(report.Results.Extra.Workloads, func(w workloadResult) bool { return w.Name == test.Name })
	if index < 0 {
		return fmt.Errorf("workload %q was absent from the recorded selection", test.Name)
	}
	prior := report.Results.Extra.Workloads[index]
	if prior.Selection == nil || len(prior.Selection.Roots) == 0 {
		return errors.New("recorded workload has no test selection")
	}
	if requested != "" && !slices.Contains(prior.Selection.Roots, requested) {
		return fmt.Errorf("root %q was absent from the recorded selection", requested)
	}
	if prior.Selection.BinarySHA256 != test.selection.BinarySHA256 || prior.TemplateSHA256 != test.templateHash ||
		prior.Fixture != test.Fixture || prior.FixtureSHA256 != test.fixtureHash {
		return errors.New("current test binary, workload template, or fixture differs from the recorded inputs")
	}
	if requested == "" {
		seen := make(map[string]bool, len(prior.Selection.Roots))
		for _, name := range prior.Selection.Roots {
			if seen[name] || !slices.Contains(test.selection.Roots, name) {
				return fmt.Errorf("recorded root %q is duplicated or absent from the current inventory", name)
			}
			seen[name] = true
		}
		test.selection.Roots = prior.Selection.Roots
	}
	return test.planWorkerImage(prior, report.RunID)
}

func (test *testConfig) planWorkerImage(prior workloadResult, replayID string) error {
	digest := imageDigest(prior.ImageID)
	if digest == "" || prior.ImageDigest != digest || prior.JobUID == "" || prior.PodUID == "" {
		return errors.New("recorded workload has no verifiable worker image observation")
	}
	template := test.jobTemplate("")
	image := template.Spec.Containers[test.workerIndex(&template.Spec)].Image
	if strings.Contains(runtimeImageRef(prior.ImageID), "@") {
		repository, _, _ := strings.Cut(image, "@")
		if tag := strings.LastIndex(repository, ":"); tag > strings.LastIndex(repository, "/") {
			repository = repository[:tag]
		}
		image = repository + "@" + digest
	} else if replayID != "" && (!strings.Contains(image, "@") || imageDigest(image) == "") {
		return errors.New("recorded image ID has no repository digest. Configure the worker image by digest to enable replay")
	}
	test.replay = &replayPlan{runID: replayID, image: image, digest: digest}
	return nil
}
