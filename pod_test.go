package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
)

const examplePod = `apiVersion: v1
kind: Pod
metadata:
  name: original
  namespace: original
  labels:
    batch.kubernetes.io/job-name: original
    component: integration
  annotations:
    example.test/key: value
spec:
  restartPolicy: Always
  automountServiceAccountToken: true
  securityContext:
    fsGroup: 2200
  nodeSelector:
    kubernetes.io/arch: amd64
  initContainers:
    - name: prepare
      image: example/setup
  containers:
    - name: peer
      image: example/peer
    - name: worker
      image: example/worker
      terminationMessagePath: /tmp/report.xml
      env:
        - name: EXPANDED
          value: $(PEIRA_NAMESPACE)
        - name: PEIRA_REPORT_PATH
          value: /override
      resources:
        requests:
          cpu: 25m
`

func writePodFile(t *testing.T, root, path, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, path), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPodWorkloadTemplate(t *testing.T) {
	root := t.TempDir()
	writePodFile(t, root, "worker.yaml", examplePod)
	for _, evidence := range []bool{false, true} {
		test := testConfig{Name: "probe", Pod: "worker.yaml", Container: "worker", Report: "junit", Evidence: evidence}
		if err := test.loadPod(root); err != nil {
			t.Fatal(err)
		}
		template := test.jobTemplate("disposable")
		if template.Name != "" || template.Namespace != "" || template.Labels[batch.JobNameLabel] != "" ||
			template.Labels["component"] != "integration" || template.Annotations["example.test/key"] != "value" {
			t.Fatalf("template metadata: %+v", template.ObjectMeta)
		}
		pod := template.Spec
		if pod.RestartPolicy != core.RestartPolicyNever || !*pod.AutomountServiceAccountToken ||
			*pod.SecurityContext.FSGroup != 2200 || pod.NodeSelector["kubernetes.io/arch"] != "amd64" ||
			pod.InitContainers[0].Name != "prepare" {
			t.Fatalf("template spec: %+v", pod)
		}
		peer, worker := pod.Containers[0], pod.Containers[1]
		if peer.Name != "peer" || len(peer.Env) != 0 || len(peer.VolumeMounts) != 0 ||
			worker.Name != "worker" || worker.Resources.Requests.Cpu().MilliValue() != 25 {
			t.Fatalf("template containers: %+v", pod.Containers)
		}
		wantPath := "/tmp/report.xml"
		if evidence {
			wantPath = evidenceDir + "/report.xml"
			if len(pod.Containers) != 3 || pod.Containers[2].Name != evidenceContainer ||
				len(worker.VolumeMounts) != 1 || worker.VolumeMounts[0].MountPath != evidenceDir {
				t.Fatalf("evidence not mounted on selected container: %+v", pod.Containers)
			}
		} else if len(pod.Containers) != 2 || worker.TerminationMessagePath != wantPath {
			t.Fatalf("inline report path: %q", worker.TerminationMessagePath)
		}
		wantEnv := []core.EnvVar{
			{Name: "PEIRA_TEST_ID", Value: "probe"}, {Name: "PEIRA_NAMESPACE", Value: "disposable"},
		}
		if evidence {
			wantEnv = append(wantEnv, core.EnvVar{Name: "PEIRA_EVIDENCE_DIR", Value: evidenceDir})
		}
		wantEnv = append(wantEnv, core.EnvVar{Name: "PEIRA_REPORT_PATH", Value: wantPath}, core.EnvVar{Name: "EXPANDED", Value: "$(PEIRA_NAMESPACE)"})
		if !slices.EqualFunc(worker.Env, wantEnv, func(a, b core.EnvVar) bool { return a == b }) {
			t.Fatalf("worker env: %+v", worker.Env)
		}
		template.Labels["component"] = "changed"
		other := test.jobTemplate("other")
		if other.Labels["component"] != "integration" || other.Spec.Containers[1].Env[1].Value != "other" {
			t.Fatal("template generation mutated the source Pod")
		}
	}
}

func TestPodSelectionAndValidation(t *testing.T) {
	for _, entry := range []struct {
		name, contents, selected, want, wantErr string
	}{
		{name: "only container", contents: strings.ReplaceAll(examplePod, "    - name: peer\n      image: example/peer\n", ""), want: "worker"},
		{name: "default test", contents: strings.Replace(examplePod, "name: worker", "name: test", 1), want: "test"},
		{name: "pick worker", contents: examplePod, selected: "worker", want: "worker"},
		{name: "missing selection", contents: examplePod, wantErr: `test container "test" is missing`},
		{name: "multiple documents", contents: examplePod + "---\n" + examplePod, selected: "worker", wantErr: "single Pod document"},
		{name: "wrong kind", contents: strings.Replace(examplePod, "kind: Pod", "kind: Job", 1), selected: "worker", wantErr: "kind Pod"},
		{name: "unknown field", contents: strings.Replace(examplePod, "nodeSelector:", "nodeSelectors:", 1), selected: "worker", wantErr: "nodeSelectors"},
		{name: "reserved evidence name", contents: strings.Replace(examplePod, "name: peer", "name: peira-evidence", 1), selected: "worker", wantErr: "reserves the container name"},
	} {
		t.Run(entry.name, func(t *testing.T) {
			root := t.TempDir()
			writePodFile(t, root, "worker.yaml", entry.contents)
			test := testConfig{Pod: "worker.yaml", Container: entry.selected, Evidence: true}
			err := test.loadPod(root)
			if entry.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), entry.wantErr) {
					t.Fatalf("loadPod: %v, want %q", err, entry.wantErr)
				}
			} else if err != nil || test.testContainer() != entry.want {
				t.Fatalf("selected %q, error %v, want %q", test.testContainer(), err, entry.want)
			}
		})
	}
}

func TestPreflightReadsSelectedPod(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".peira"), 0700); err != nil {
		t.Fatal(err)
	}
	writePodFile(t, root, ".peira/config.yaml", `tests:
  - name: example/invalid
    groups: [invalid]
    pod: .peira/missing.yaml
    report: junit
  - name: example/inline
    groups: [inline]
    image: example/worker
    command: [/test]
    report: junit
`)
	for group, want := range map[string]string{"invalid": "Pod file .peira/missing.yaml", "inline": "load Kubernetes context"} {
		err := runCLI(t.Context(), []string{"run", "--group", group, "--kubeconfig", filepath.Join(root, "missing-kubeconfig")}, root, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("group %q: got %v, want %q", group, err, want)
		}
	}
}
