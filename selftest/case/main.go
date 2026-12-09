package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/tools/clientcmd"
)

type handle struct {
	Name string    `json:"name"`
	UID  types.UID `json:"uid"`
}

type observation struct {
	JobUID    types.UID           `json:"jobUid"`
	Status    string              `json:"status"`
	Log       string              `json:"log"`
	Evidence  string              `json:"evidence"`
	ExitCode  *int32              `json:"exitCode"`
	Error     string              `json:"error"`
	Condition *batch.JobCondition `json:"condition"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 1 {
		return errors.New("expected render, render-error, drive, or cancel")
	}
	namespace := os.Getenv("PEIRA_NAMESPACE")
	if namespace == "" {
		return errors.New("Peira did not assign a namespace")
	}
	if args[0] == "render" || args[0] == "render-error" {
		data, err := os.ReadFile("selftest/case/fixture.yaml")
		if err != nil {
			return err
		}
		fmt.Print(strings.ReplaceAll(string(data), "CASE_NAMESPACE", namespace))
		if args[0] == "render-error" {
			return errors.New("intentional renderer failure after writing output")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	checkErr := continuity(ctx, namespace, args[0] == "cancel")
	type failure struct {
		Message string `xml:"message,attr"`
	}
	suite := struct {
		XMLName xml.Name `xml:"testsuite"`
		Case    struct {
			Name    string   `xml:"name,attr"`
			Failure *failure `xml:"failure,omitempty"`
		} `xml:"testcase"`
	}{}
	suite.Case.Name = "old handle survives fixture replacement"
	if checkErr != nil {
		suite.Case.Failure = &failure{Message: checkErr.Error()}
		fmt.Fprintln(os.Stderr, checkErr)
	}
	report, err := xml.Marshal(suite)
	if err != nil {
		return err
	}
	return os.WriteFile(os.Getenv("PEIRA_REPORT_PATH"), report, 0600)
}

func continuity(ctx context.Context, namespace string, cancel bool) error {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = os.Getenv("PEIRA_KUBECONFIG")
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: os.Getenv("PEIRA_CONTEXT")})
	cfg, err := loader.ClientConfig()
	if err != nil {
		return err
	}
	client, err := coreclient.NewForConfig(cfg)
	if err != nil {
		return err
	}
	pods, claims := client.Pods(namespace), client.PersistentVolumeClaims(namespace)
	const podName = "case-fixture-0"
	before, err := pods.Get(ctx, podName, meta.GetOptions{})
	if err != nil {
		return err
	}
	claim, err := claims.Get(ctx, "case-state", meta.GetOptions{})
	if err != nil {
		return err
	}
	seed, err := start(ctx, runtimeJob("seed", "case-seed", namespace, "", "", 60))
	if err != nil {
		return err
	}
	seedLog, err := awaitSuccess(ctx, seed)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("PEIRA_CASE_DIR"), seedLog.Log))
	if err != nil {
		return err
	}
	oldHandle := strings.TrimSpace(string(data))
	if oldHandle == "" {
		return errors.New("seed returned no handle")
	}
	worker := runtimeJob("overlap", "case-overlap", namespace, oldHandle, before.UID, 90)
	overlap, err := start(ctx, core.Pod{TypeMeta: meta.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: meta.ObjectMeta{Name: worker.Name}, Spec: worker.Spec.Template.Spec})
	if err != nil {
		return err
	}
	if err := wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		list, err := pods.List(ctx, meta.ListOptions{LabelSelector: batch.ControllerUidLabel + "=" + string(overlap.UID)})
		if err != nil || len(list.Items) == 0 {
			return false, err
		}
		for _, status := range list.Items[0].Status.ContainerStatuses {
			if status.State.Terminated != nil {
				return false, errors.New("overlapping worker ended before fixture replacement")
			}
			if status.State.Running != nil {
				log, err := pods.GetLogs(list.Items[0].Name, &core.PodLogOptions{Container: "worker"}).DoRaw(ctx)
				return bytes.Contains(log, []byte("waiting for replacement")), err
			}
		}
		return false, nil
	}); err != nil {
		return err
	}
	if cancel {
		if err := os.WriteFile(filepath.Join(os.Getenv("PEIRA_CASE_DIR"), "cancel-ready"), []byte(namespace), 0600); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
	if err := pods.Delete(ctx, before.Name, meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &before.UID}}); err != nil {
		return err
	}
	var after types.UID
	if err := wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current, err := pods.Get(ctx, podName, meta.GetOptions{})
		if err != nil || current.UID == before.UID {
			return false, nil
		}
		for _, condition := range current.Status.Conditions {
			if condition.Type == core.PodReady && condition.Status == core.ConditionTrue {
				after = current.UID
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return err
	}
	if _, err := awaitSuccess(ctx, overlap); err != nil {
		return err
	}
	read, err := start(ctx, runtimeJob("read", "case-read", namespace, oldHandle, "", 60), "--evidence")
	if err != nil {
		return err
	}
	readResult, err := awaitSuccess(ctx, read)
	if err != nil || readResult.Evidence == "" {
		return fmt.Errorf("read evidence missing or unsuccessful: %+v, %v", readResult, err)
	}
	invalid, err := start(ctx, runtimeJob("invalid-handle", "case-read", namespace, "invalid", "", 60))
	if err != nil {
		return err
	}
	var rejected observation
	if err := peiraJob(ctx, nil, &rejected, "await", invalid.Name, string(invalid.UID)); err != nil {
		return err
	}
	if rejected.Status != "failed" || rejected.ExitCode == nil || *rejected.ExitCode != 1 || rejected.Error != "" || rejected.Log == "" {
		return fmt.Errorf("invalid handle did not produce the expected raw Job failure: %+v", rejected)
	}
	deadline, err := start(ctx, runtimeJob("deadline", "case-overlap", namespace, oldHandle, after, 8))
	if err != nil {
		return err
	}
	var timedOut observation
	if err := peiraJob(ctx, nil, &timedOut, "await", deadline.Name, string(deadline.UID)); err != nil {
		return err
	}
	if timedOut.Status != "failed" || timedOut.Condition == nil || timedOut.Condition.Reason != "DeadlineExceeded" || timedOut.Error != "" {
		return fmt.Errorf("expected Job deadline was not observed: %+v", timedOut)
	}
	current, err := claims.Get(ctx, claim.Name, meta.GetOptions{})
	if err != nil || current.UID != claim.UID || current.Spec.VolumeName != claim.Spec.VolumeName {
		return fmt.Errorf("fixture storage claim changed: %v", err)
	}
	evidence := map[string]types.UID{"oldPodUid": before.UID, "newPodUid": after, "pvcUid": claim.UID}
	return json.NewEncoder(os.Stdout).Encode(evidence)
}

func runtimeJob(name, mode, namespace, oldHandle string, previous types.UID, deadline int64) batch.Job {
	no := false
	grace := int64(1)
	return batch.Job{
		TypeMeta: meta.TypeMeta{APIVersion: "batch/v1", Kind: "Job"}, ObjectMeta: meta.ObjectMeta{Name: name},
		Spec: batch.JobSpec{ActiveDeadlineSeconds: &deadline, Template: core.PodTemplateSpec{Spec: core.PodSpec{
			RestartPolicy: core.RestartPolicyNever, ServiceAccountName: "case-worker", AutomountServiceAccountToken: &no,
			TerminationGracePeriodSeconds: &grace,
			Containers: []core.Container{{Name: "worker", Image: "peira-selftest:case-v1", Args: []string{mode},
				Env: []core.EnvVar{
					{Name: "CASE_NAMESPACE", Value: namespace}, {Name: "OLD_HANDLE", Value: oldHandle},
					{Name: "PREVIOUS_POD_UID", Value: string(previous)},
					{Name: "WORKER_ACCOUNT", ValueFrom: &core.EnvVarSource{FieldRef: &core.ObjectFieldSelector{FieldPath: "spec.serviceAccountName"}}},
				},
				VolumeMounts: []core.VolumeMount{{Name: "config", MountPath: "/case-config", ReadOnly: true}},
			}},
			Volumes: []core.Volume{{Name: "config", VolumeSource: core.VolumeSource{ConfigMap: &core.ConfigMapVolumeSource{
				LocalObjectReference: core.LocalObjectReference{Name: "case-config"},
			}}}},
		}}},
	}
}

func start(ctx context.Context, manifest any, flags ...string) (handle, error) {
	var result handle
	err := peiraJob(ctx, manifest, &result, append([]string{"start"}, flags...)...)
	if err == nil && (result.Name == "" || result.UID == "") {
		err = errors.New("missing Job identity")
	}
	return result, err
}

func awaitSuccess(ctx context.Context, id handle) (observation, error) {
	var result observation
	if err := peiraJob(ctx, nil, &result, "await", id.Name, string(id.UID)); err != nil {
		return result, err
	}
	if result.Status != "complete" || result.JobUID != id.UID || result.ExitCode == nil || *result.ExitCode != 0 || result.Log == "" || result.Error != "" {
		return result, fmt.Errorf("Job %s did not complete successfully: %+v", id.Name, result)
	}
	return result, nil
}

func peiraJob(ctx context.Context, manifest, result any, args ...string) error {
	cmd := exec.CommandContext(ctx, os.Getenv("PEIRA_BIN"), append([]string{"job"}, args...)...)
	if manifest != nil {
		data, err := json.Marshal(manifest)
		if err != nil {
			return err
		}
		cmd.Stdin = bytes.NewReader(data)
	}
	data, err := cmd.Output()
	if err != nil {
		if failure, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("peira job %s: %w: %s", args[0], err, failure.Stderr)
		}
		return err
	}
	return json.Unmarshal(data, result)
}
