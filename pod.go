package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	kyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

func (test *testConfig) loadPod(root string) error {
	file, err := os.Open(filepath.Join(root, test.Pod))
	if err != nil {
		return err
	}
	defer file.Close()
	document, err := readManifest(file, "Pod")
	if err != nil {
		return err
	}
	var pod core.Pod
	if err := yaml.UnmarshalStrict(document, &pod); err != nil {
		return err
	}
	if pod.APIVersion != "v1" || pod.Kind != "Pod" {
		return errors.New("expected apiVersion v1 and kind Pod")
	}
	if err := test.selectWorker(&pod.Spec); err != nil {
		return err
	}
	for _, key := range []string{batch.JobNameLabel, batch.ControllerUidLabel, "job-name", "controller-uid"} {
		delete(pod.Labels, key)
	}
	test.podTemplate = &core.PodTemplateSpec{ObjectMeta: meta.ObjectMeta{Labels: pod.Labels, Annotations: pod.Annotations}, Spec: pod.Spec}
	return nil
}

func readManifest(input io.Reader, kind string) ([]byte, error) {
	reader := kyaml.NewYAMLReader(bufio.NewReader(input))
	document, err := reader.Read()
	if err != nil {
		return nil, err
	}
	if _, err := reader.Read(); err != io.EOF {
		return nil, fmt.Errorf("expected a single %s document", kind)
	}
	return document, nil
}

func (test *testConfig) selectWorker(pod *core.PodSpec) error {
	name := test.Container
	if name == "" {
		name = "test"
		if len(pod.Containers) == 1 {
			name = pod.Containers[0].Name
		}
	}
	index := slices.IndexFunc(pod.Containers, func(c core.Container) bool { return c.Name == name })
	if name == "" || index < 0 {
		return fmt.Errorf("test container %q is missing from spec.containers. Set container to select a worker", name)
	}
	worker := pod.Containers[index]
	if (worker.RestartPolicy != nil && *worker.RestartPolicy != core.ContainerRestartPolicyNever) || len(worker.RestartPolicyRules) > 0 {
		return fmt.Errorf("Peira requires the test container %q to run without restarts", name)
	}
	if test.Evidence {
		if err := checkEvidenceStorage(pod, &worker); err != nil {
			return err
		}
	}
	test.Container = name
	return nil
}

func (test testConfig) testContainer() string {
	if test.Container != "" {
		return test.Container
	}
	return "test"
}

func (test testConfig) workerIndex(pod *core.PodSpec) int {
	return slices.IndexFunc(pod.Containers, func(c core.Container) bool { return c.Name == test.testContainer() })
}

func (test testConfig) jobTemplate(namespace string) core.PodTemplateSpec {
	template := test.podTemplate.DeepCopy()
	if template == nil {
		template = &core.PodTemplateSpec{Spec: core.PodSpec{
			Containers: []core.Container{{Name: "test", Image: test.Image, Command: test.Command}},
		}}
	}
	pod := &template.Spec
	pod.RestartPolicy = core.RestartPolicyNever
	if pod.AutomountServiceAccountToken == nil {
		var automount bool
		pod.AutomountServiceAccountToken = &automount
	}
	test.configureWorker(pod, namespace)
	if test.once != nil {
		test.configureOncePod(pod)
	}
	return *template
}

func (test testConfig) configureWorker(pod *core.PodSpec, namespace string) {
	index := test.workerIndex(pod)
	worker := &pod.Containers[index]
	if test.replay != nil {
		worker.Image = test.replay.image
	}
	destination := worker.TerminationMessagePath
	if destination == "" {
		destination = reportPath
	}
	managed := []core.EnvVar{{Name: "PEIRA_TEST_ID", Value: test.Name}, {Name: "PEIRA_NAMESPACE", Value: namespace}}
	if test.Evidence {
		managed = append(managed, core.EnvVar{Name: "PEIRA_EVIDENCE_DIR", Value: evidenceDir})
	}
	if test.Report != "" {
		if test.Evidence {
			destination = evidenceDir + "/report" + reportExtension(test.Report)
		} else {
			worker.TerminationMessagePath = destination
			worker.TerminationMessagePolicy = core.TerminationMessageReadFile
		}
		managed = append(managed, core.EnvVar{Name: "PEIRA_REPORT_PATH", Value: destination})
	}
	if test.selection != nil {
		managed = append(managed, test.selection.env()...)
	}
	worker.Env = append(managed, slices.DeleteFunc(worker.Env, func(variable core.EnvVar) bool {
		return slices.ContainsFunc(managed, func(value core.EnvVar) bool { return variable.Name == value.Name })
	})...)
	if test.Evidence {
		image := evidenceImage
		if test.once != nil {
			image = onceHelperImage
		}
		addEvidenceStorage(pod, index, image)
	}
}
