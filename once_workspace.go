package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/tools/remotecommand"
)

const (
	workspaceLimit     = 256 << 20
	workspaceGroup     = 65532
	onceHelperImage    = "docker.io/library/busybox:1.37.0-musl@sha256:f6a95d611e0a8780fabdb2aec43e31275b2720dfefa3e41b16835bfc42454478"
	onceVolume         = "peira-once"
	onceDir            = "/peira/once"
	onceBusyBox        = onceDir + "/busybox"
	onceWorkspaceDir   = onceDir + "/workspace"
	onceWorkspaceReady = "/tmp/peira-workspace-ready"
	onceEventsFile     = "events.jsonl"
	onceExitFile       = "exit-status"
)

type workspaceSnapshot struct {
	archive string
	digest  string
}

func snapshotWorkspace(ctx context.Context, source, output string) (*workspaceSnapshot, error) {
	root, err := os.OpenRoot(source)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	archive, err := os.CreateTemp("", "peira-workspace-*.tar")
	if err != nil {
		return nil, err
	}
	digest := sha256.New()
	bounded := &workspaceWriter{Writer: io.MultiWriter(archive, digest), remaining: workspaceLimit}
	writer := tar.NewWriter(bounded)
	skipOutput := relativeWorkspacePath(source, output)
	skipArchive := relativeWorkspacePath(source, archive.Name())
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if entry.Name() == ".git" || name == ".peira/results" || name == skipOutput || name == skipArchive {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		return archiveWorkspaceEntry(root, writer, name, entry)
	})
	if err := errors.Join(err, writer.Close(), archive.Close()); err != nil {
		os.Remove(archive.Name())
		return nil, err
	}
	return &workspaceSnapshot{archive: archive.Name(), digest: hex.EncodeToString(digest.Sum(nil))}, nil
}

func relativeWorkspacePath(source, path string) string {
	sourceRoot, sourceErr := filepath.Abs(source)
	path, pathErr := filepath.Abs(path)
	if sourceErr != nil || pathErr != nil {
		return ""
	}
	relative, err := filepath.Rel(sourceRoot, path)
	if err != nil || relative == "." || !filepath.IsLocal(relative) {
		return ""
	}
	return filepath.ToSlash(relative)
}

func archiveWorkspaceEntry(root *os.Root, archive *tar.Writer, name string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	localName := filepath.FromSlash(name)
	var link string
	switch {
	case info.Mode().IsRegular(), entry.IsDir():
	case info.Mode()&os.ModeSymlink != 0:
		link, err = root.Readlink(localName)
		if err != nil {
			return err
		}
		if filepath.IsAbs(link) || !filepath.IsLocal(filepath.Join(filepath.Dir(localName), link)) {
			return fmt.Errorf("workspace link %q points outside the workspace", name)
		}
		if _, err := root.Stat(localName); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("resolve workspace link %q: %w", name, err)
		}
	default:
		return fmt.Errorf("unsupported workspace file %q", name)
	}
	header, err := tar.FileInfoHeader(info, filepath.ToSlash(link))
	if err != nil {
		return err
	}
	header.Name = name
	header.Uid, header.Gid, header.Uname, header.Gname = 0, workspaceGroup, "", ""
	header.Mode = header.Mode&0777 | (header.Mode&0700)>>3 | 0060
	if entry.IsDir() {
		header.Mode |= 02110
	}
	if err := archive.WriteHeader(header); err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	file, err := root.Open(localName)
	if err != nil {
		return err
	}
	_, err = io.Copy(archive, file)
	return errors.Join(err, file.Close())
}

type workspaceWriter struct {
	io.Writer
	remaining int
}

func (writer *workspaceWriter) Write(data []byte) (int, error) {
	if len(data) > writer.remaining {
		return 0, fmt.Errorf("workspace archive exceeds %d MiB", workspaceLimit>>20)
	}
	n, err := writer.Writer.Write(data)
	writer.remaining -= n
	return n, err
}

func (test testConfig) configureOncePod(pod *core.PodSpec) {
	worker := &pod.Containers[test.workerIndex(pod)]
	worker.Command = make([]string, len(test.Command))
	for i, arg := range test.Command {
		worker.Command[i] = strings.ReplaceAll(arg, "$", "$$")
	}
	if test.once.workspace == nil && !test.Evidence {
		return
	}
	volume := core.VolumeMount{Name: onceVolume, MountPath: onceDir}
	limit := resource.NewQuantity(workspaceLimit+(4<<20), resource.BinarySI)
	pod.Volumes = append(pod.Volumes, core.Volume{Name: onceVolume, VolumeSource: core.VolumeSource{
		EmptyDir: &core.EmptyDirVolumeSource{SizeLimit: limit},
	}})
	if pod.SecurityContext == nil {
		pod.SecurityContext = &core.PodSecurityContext{}
	}
	group := int64(workspaceGroup)
	pod.SecurityContext.FSGroup = &group
	pod.NodeSelector = map[string]string{"kubernetes.io/os": "linux"}
	setup := ""
	if test.Evidence {
		setup = "cp /bin/busybox " + onceBusyBox + "\n"
		worker.Command = append([]string{onceBusyBox, "sh", "-c", onceCaptureCommand, "peira"}, worker.Command...)
	}
	if test.once.workspace != nil {
		setup += "until [ -f " + onceWorkspaceReady + " ]; do sleep 0.2; done"
		worker.WorkingDir = onceWorkspaceDir
	}
	pod.InitContainers = append(pod.InitContainers, core.Container{
		Name: onceVolume, Image: onceHelperImage, Command: []string{"/bin/sh", "-ec", setup},
		VolumeMounts: []core.VolumeMount{volume},
	})
	worker.VolumeMounts = append(worker.VolumeMounts, volume)
}

const onceCaptureCommand = `
capture=/peira/evidence
{ "$@"; printf '%s\n' "$?" > "$capture/command-status"; } 2>"$capture/stderr.log" | /peira/once/busybox tee "$capture/events.jsonl"
captured=$?
/peira/once/busybox cat "$capture/stderr.log" >&2
if [ "$captured" != 0 ] || ! read -r status < "$capture/command-status"; then
  exit 125
fi
/peira/once/busybox mv "$capture/command-status" "$capture/exit-status" || exit 125
exit "$status"
`

const onceUploadCommand = `
expected=$1
destination=$2
group=$3
ready=$4
archive=$(mktemp)
trap 'rm -f "$archive"' EXIT
cat > "$archive"
printf '%s  %s\n' "$expected" "$archive" | sha256sum -c - >/dev/null
mkdir -p "$destination"
chgrp "$group" "$destination"
chmod 2770 "$destination"
tar -xf "$archive" -C "$destination"
touch "$ready"
`

func (c cluster) uploadOnceWorkspace(ctx context.Context, namespace string, job *batch.Job, snapshot *workspaceSnapshot) (*core.Pod, error) {
	var pod *core.Pod
	err := wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current, err := c.workloadPod(ctx, namespace, job)
		if err != nil || current == nil {
			return false, err
		}
		pod = current
		for _, status := range pod.Status.InitContainerStatuses {
			if status.Name == onceVolume {
				if term := status.State.Terminated; term != nil {
					return false, fmt.Errorf("workspace init container exited %d: %s", term.ExitCode, term.Reason)
				}
				return status.State.Running != nil, nil
			}
		}
		return false, nil
	})
	if err != nil {
		return pod, err
	}
	archive, err := os.Open(snapshot.archive)
	if err != nil {
		return pod, err
	}
	defer archive.Close()
	var stderr bytes.Buffer
	err = c.streamContainer(ctx, namespace, pod.Name, onceVolume,
		remotecommand.StreamOptions{Stdin: archive, Stdout: io.Discard, Stderr: &stderr},
		"/bin/sh", "-ec", onceUploadCommand, "peira", snapshot.digest, onceWorkspaceDir, strconv.Itoa(workspaceGroup), onceWorkspaceReady)
	if err != nil && stderr.Len() > 0 {
		return pod, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return pod, err
}
