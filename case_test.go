package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	core "k8s.io/api/core/v1"
)

const runtimeManifest = `apiVersion: batch/v1
kind: Job
metadata:
  name: seed
spec:
  activeDeadlineSeconds: 17
  template:
    spec:
      serviceAccountName: case-worker
      automountServiceAccountToken: false
      containers:
        - name: worker
          image: example/worker
          env:
            - name: FIXTURE_ADDRESS
              value: 'pd.case:2379'
          volumeMounts:
            - name: data
              mountPath: /data
      volumes:
        - name: data
          emptyDir: {}
`

func TestPrepareCaseJobPreservesRuntimeSettings(t *testing.T) {
	job, test, err := prepareCaseJob("case", "continuity", caseJobRequest{Manifest: []byte(runtimeManifest)})
	if err != nil {
		t.Fatal(err)
	}
	pod := job.Spec.Template.Spec
	if job.Namespace != "case" || job.Name != "seed" || *job.Spec.ActiveDeadlineSeconds != 17 ||
		*job.Spec.BackoffLimit != 0 || pod.RestartPolicy != core.RestartPolicyNever ||
		pod.ServiceAccountName != "case-worker" || *pod.AutomountServiceAccountToken || test.testContainer() != "worker" {
		t.Fatalf("runtime Job settings: %+v", job)
	}
	worker := pod.Containers[0]
	if len(worker.Env) != 1 || worker.Env[0].Value != "pd.case:2379" || worker.VolumeMounts[0].MountPath != "/data" ||
		len(pod.Containers) != 1 || worker.TerminationMessagePath != "" {
		t.Fatalf("raw Job worker settings: %+v", worker)
	}
	job, _, err = prepareCaseJob("case", "continuity", caseJobRequest{Manifest: []byte(runtimeManifest), Report: "junit", Evidence: true})
	if err != nil {
		t.Fatal(err)
	}
	pod = job.Spec.Template.Spec
	if *job.Spec.ActiveDeadlineSeconds != 17 || len(pod.Containers) != 2 || pod.Containers[1].Name != evidenceContainer ||
		!slices.ContainsFunc(pod.Containers[0].Env, func(env core.EnvVar) bool {
			return env.Name == "PEIRA_REPORT_PATH" && env.Value == evidenceDir+"/report.xml"
		}) {
		t.Fatalf("opt-in report worker settings: %+v", job)
	}
}

func TestRejectIncompatibleCaseJobs(t *testing.T) {
	for _, item := range []struct{ name, manifest, message string }{
		{"other namespace", strings.Replace(runtimeManifest, "name: seed", "name: seed\n  namespace: another", 1), "case namespace"},
		{"parallel Job", strings.Replace(runtimeManifest, "  activeDeadline", "  parallelism: 2\n  activeDeadline", 1), "one non-retrying worker"},
		{"automatic deletion", strings.Replace(runtimeManifest, "  activeDeadline", "  ttlSecondsAfterFinished: 0\n  activeDeadline", 1), "Peira cleanup"},
		{"multiple manifests", runtimeManifest + "---\n" + runtimeManifest, "single Pod or Job document"},
	} {
		t.Run(item.name, func(t *testing.T) {
			_, _, err := prepareCaseJob("case", "continuity", caseJobRequest{Manifest: []byte(item.manifest)})
			if err == nil || !strings.Contains(err.Error(), item.message) {
				t.Fatalf("got %v, want %q", err, item.message)
			}
		})
	}
}

func TestCaseVerdictRequiresStructuredReport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "case.xml")
	if _, err := readCaseReport(path, "junit"); err == nil {
		t.Fatal("case report is absent")
	}
	writePodFile(t, dir, "case.xml", `<testsuite><testcase name="original handle"/></testsuite>`)
	cases, err := readCaseReport(path, "junit")
	if err != nil || len(cases) != 1 || cases[0].Name != "original handle" || cases[0].Status != "passed" {
		t.Fatalf("unexpected structured verdict: %+v, %v", cases, err)
	}
}
