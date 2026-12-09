package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"
)

type caseJobRequest struct {
	Manifest  []byte `json:"manifest"`
	Container string `json:"container,omitempty"`
	Report    string `json:"report,omitempty"`
	Evidence  bool   `json:"evidence,omitempty"`
	Events    string `json:"events,omitempty"`
}

type caseJobHandle struct {
	Name string    `json:"name"`
	UID  types.UID `json:"uid"`
}

type caseJobResult struct {
	jobIdentity
	Container    string              `json:"container"`
	Status       string              `json:"status"`
	Condition    *batch.JobCondition `json:"condition,omitempty"`
	ExitCode     *int32              `json:"exitCode,omitempty"`
	Log          string              `json:"log,omitempty"`
	Report       string              `json:"report,omitempty"`
	Evidence     string              `json:"evidence,omitempty"`
	Tests        []testCase          `json:"tests,omitempty"`
	FirstFailure *liveFailure        `json:"firstFailure,omitempty"`
	Error        string              `json:"error,omitempty"`
}

func prepareCaseJob(namespace, caseName string, request caseJobRequest) (batch.Job, testConfig, error) {
	job := batch.Job{}
	test := testConfig{Name: caseName, Container: request.Container, Report: request.Report, Evidence: request.Evidence, Events: request.Events, caseJob: true}
	if test.Report != "" && test.Report != "junit" && test.Report != "ctrf" {
		return job, test, errors.New("Job report must be junit or ctrf when supplied")
	}
	if test.Events != "" && test.Events != "test2json" {
		return job, test, errors.New("Job events must be test2json when supplied")
	}
	document, err := readManifest(bytes.NewReader(request.Manifest), "Pod or Job")
	if err != nil {
		return job, test, err
	}
	var kind meta.TypeMeta
	if err := yaml.Unmarshal(document, &kind); err != nil {
		return job, test, err
	}
	switch {
	case kind.APIVersion == "batch/v1" && kind.Kind == "Job":
		if err := yaml.UnmarshalStrict(document, &job); err != nil {
			return job, test, err
		}
	case kind.APIVersion == "v1" && kind.Kind == "Pod":
		var pod core.Pod
		if err := yaml.UnmarshalStrict(document, &pod); err != nil {
			return job, test, err
		}
		job.Name, job.Namespace = pod.Name, pod.Namespace
		job.Spec.Template = core.PodTemplateSpec{ObjectMeta: pod.ObjectMeta, Spec: pod.Spec}
	default:
		return job, test, errors.New("expected a batch/v1 Job or v1 Pod")
	}
	if len(job.Name) > 63 || len(validation.IsDNS1123Subdomain(job.Name)) != 0 {
		return job, test, errors.New("Job requires metadata.name as a DNS subdomain of at most 63 characters")
	}
	template := &job.Spec.Template
	if job.Namespace != "" && job.Namespace != namespace || template.Namespace != "" && template.Namespace != namespace {
		return job, test, fmt.Errorf("Job must target the case namespace %q", namespace)
	}
	spec := &job.Spec
	if (spec.Parallelism != nil && *spec.Parallelism != 1) || (spec.Completions != nil && *spec.Completions != 1) ||
		(spec.CompletionMode != nil && *spec.CompletionMode != batch.NonIndexedCompletion) ||
		(spec.BackoffLimit != nil && *spec.BackoffLimit != 0) || spec.PodFailurePolicy != nil ||
		spec.Selector != nil || (spec.ManualSelector != nil && *spec.ManualSelector) ||
		(spec.Suspend != nil && *spec.Suspend) || spec.TTLSecondsAfterFinished != nil || spec.ManagedBy != nil {
		return job, test, errors.New("case Jobs require one non-retrying worker Pod with Kubernetes ownership and Peira cleanup")
	}
	var noRetries int32
	spec.BackoffLimit = &noRetries
	if template.Spec.RestartPolicy == "" {
		template.Spec.RestartPolicy = core.RestartPolicyNever
	}
	if template.Spec.RestartPolicy != core.RestartPolicyNever {
		return job, test, errors.New("case Jobs require restartPolicy: Never")
	}
	if err := test.selectWorker(&template.Spec); err != nil {
		return job, test, err
	}
	job.ObjectMeta = meta.ObjectMeta{Name: job.Name, Namespace: namespace, Labels: job.Labels, Annotations: job.Annotations}
	job.Status = batch.JobStatus{}
	template.ObjectMeta = meta.ObjectMeta{Labels: template.Labels, Annotations: template.Annotations}
	if test.Report != "" || test.Evidence {
		test.configureWorker(&template.Spec, namespace)
	}
	return job, test, nil
}

func caseJobObservation(result jobResult, test testConfig, dir, name string) caseJobResult {
	observation := caseJobResult{
		jobIdentity: result.identity, Container: test.testContainer(), Condition: result.condition,
		ExitCode: result.exitCode, FirstFailure: result.firstFailure, Tests: result.cases,
		Status: "unfinished",
	}
	if result.condition != nil {
		observation.Status = "complete"
		if result.condition.Type == batch.JobFailed {
			observation.Status = "failed"
		}
	}
	if result.err != nil {
		observation.Error = result.err.Error()
	}
	log, report, archive := name+".log", name+reportExtension(test.Report), "evidence.tar"
	if _, err := os.Stat(filepath.Join(dir, log)); err == nil {
		observation.Log = filepath.Join("jobs", name, log)
	}
	if _, err := os.Stat(filepath.Join(dir, report)); test.Report != "" && err == nil {
		observation.Report = filepath.Join("jobs", name, report)
	}
	if _, err := os.Stat(filepath.Join(dir, archive)); err == nil {
		observation.Evidence = filepath.Join("jobs", name, archive)
	}
	return observation
}
