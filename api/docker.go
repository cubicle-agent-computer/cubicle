package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// Backend runs sandboxes. Kube (the default) uses a Kubernetes warm pool; Docker runs each
// sandbox as a local container so Cubicle can be tried with nothing but Docker installed.
type Backend interface {
	Claim(ctx context.Context, id string) (string, error)
	WaitIsolated(ctx context.Context, pod string) error
	PodIP(ctx context.Context, pod string) (string, error)
	Exec(ctx context.Context, pod, cmd string) (ExecResult, error)
	ExecArgs(ctx context.Context, pod string, args ...string) (ExecResult, error)
	WriteFile(ctx context.Context, pod, path string, data io.Reader) (ExecResult, error)
	ReadFile(ctx context.Context, pod, path string) (ExecResult, error)
	Kill(ctx context.Context, pod string) error
	Release(ctx context.Context, id string) error
	Snapshot(ctx context.Context, pod string) (map[string]FileInfo, error)
}

// Docker mirrors the Kubernetes sandbox pod with one container per sandbox: the same image,
// user, HOME and working directory, all capabilities dropped, no privilege escalation, and
// no network at all (local mode has no egress proxy yet). Runtime is "runsc" (gVisor) when
// Docker has it registered; plain runc shares the host kernel and is weaker isolation.
type Docker struct {
	Image   string
	Runtime string
}

// DockerRuntime returns "runsc" if Docker has gVisor registered, else "runc".
func DockerRuntime(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{json .Runtimes}}").Output()
	if err != nil {
		return "", fmt.Errorf("docker isn't reachable (is the daemon running?): %w", err)
	}
	if strings.Contains(string(out), `"runsc"`) {
		return "runsc", nil
	}
	return "runc", nil
}

func (d Docker) run(ctx context.Context, stdin io.Reader, args ...string) (ExecResult, error) {
	start := time.Now()
	cmd := exec.CommandContext(ctx, "docker", args...)
	var out, errb bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &out, &errb
	err := cmd.Run()
	r := ExecResult{Stdout: out.String(), Stderr: errb.String(), Millis: time.Since(start).Milliseconds()}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		r.ExitCode = ee.ExitCode()
		return r, nil
	}
	return r, err
}

func (d Docker) get(ctx context.Context, args ...string) (string, error) {
	r, err := d.run(ctx, nil, args...)
	if err == nil && r.ExitCode != 0 {
		err = fmt.Errorf("docker %s: %s", args[0], strings.TrimSpace(r.Stderr))
	}
	return strings.TrimSpace(r.Stdout), err
}

// Claim starts a fresh container named after the sandbox; the container name is the "pod".
func (d Docker) Claim(ctx context.Context, id string) (string, error) {
	tmp := func(dir, size string) []string {
		return []string{"--tmpfs", dir + ":rw,exec,size=" + size + ",uid=1000,gid=1000,mode=0755"}
	}
	args := []string{"run", "-d", "--name", id, "--label", "cubicle.dev/managed=true",
		"--runtime", d.Runtime, "--network", "none",
		"--user", "1000:1000", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--read-only", "--pids-limit", "512", "--memory", "2g",
		"-e", "HOME=/home/agent",
		"-e", "PATH=/home/agent/.local/bin:/usr/local/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/sbin:/bin",
		"-w", "/workspace"}
	args = append(args, tmp("/tmp", "1g")...)
	args = append(args, tmp("/home/agent", "2g")...)
	args = append(args, tmp("/workspace", "4g")...)
	args = append(args, d.Image, "sleep", "infinity")
	if _, err := d.get(ctx, args...); err != nil {
		return "", err
	}
	return id, nil
}

// WaitIsolated confirms from inside the guest that it can't open a connection out.
func (d Docker) WaitIsolated(ctx context.Context, pod string) error {
	r, err := d.run(ctx, nil, "exec", pod, "python3", "-c", probeTCP, "1.1.1.1", "443", "1")
	if err != nil {
		return err
	}
	if r.ExitCode == 0 {
		return fmt.Errorf("sandbox %s can reach the internet; refusing to hand it out", pod)
	}
	return nil
}

func (d Docker) PodIP(ctx context.Context, pod string) (string, error) {
	return "", errors.New("the docker backend has no egress proxy")
}

func (d Docker) Exec(ctx context.Context, pod, cmd string) (ExecResult, error) {
	return d.run(ctx, nil, "exec", pod, "sh", "-c", cmd)
}

func (d Docker) ExecArgs(ctx context.Context, pod string, args ...string) (ExecResult, error) {
	return d.run(ctx, nil, append([]string{"exec", pod}, args...)...)
}

func (d Docker) WriteFile(ctx context.Context, pod, path string, data io.Reader) (ExecResult, error) {
	return d.run(ctx, data, "exec", "-i", pod, "sh", "-c", `mkdir -p "$(dirname "$1")" && cat > "$1"`, "_", path)
}

func (d Docker) ReadFile(ctx context.Context, pod, path string) (ExecResult, error) {
	return d.run(ctx, nil, "exec", pod, "cat", path)
}

func (d Docker) Kill(ctx context.Context, pod string) error {
	_, err := d.get(ctx, "rm", "-f", pod)
	return err
}

func (d Docker) Release(ctx context.Context, id string) error {
	r, err := d.run(ctx, nil, "rm", "-f", id)
	if err == nil && r.ExitCode != 0 && !strings.Contains(r.Stderr, "No such container") {
		err = fmt.Errorf("docker rm: %s", strings.TrimSpace(r.Stderr))
	}
	return err
}

func (d Docker) Snapshot(ctx context.Context, pod string) (map[string]FileInfo, error) {
	r, err := d.run(ctx, nil, "exec", pod, "sh", "-c", snapshotCmd)
	if err != nil {
		return nil, err
	}
	return parseSnapshot(r.Stdout), nil
}
