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
// user, HOME and working directory, all capabilities dropped and no privilege escalation.
// Runtime is "runsc" (gVisor) when Docker has it registered; plain runc shares the host
// kernel and is weaker isolation. With no Network the sandbox has no network at all. With
// one, it joins that internal network (no route out, no DNS) whose only other member is the
// egress proxy at Proxy, and trusts the bundle in CADir (public roots + the proxy's CA).
type Docker struct {
	Image   string
	Runtime string
	Network string // internal Docker network shared with the egress proxy ("" = --network none)
	Proxy   string // the proxy's URL on that network, e.g. http://172.18.0.2:3128
	CADir   string // host dir with ca-bundle.pem and cubicle-ca.pem, mounted at /etc/cubicle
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
		"--runtime", d.Runtime,
		"--user", "1000:1000", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--read-only", "--pids-limit", "512", "--memory", "2g",
		"-e", "HOME=/home/agent",
		"-e", "PATH=/home/agent/.local/bin:/usr/local/bin:/usr/local/sbin:/usr/sbin:/usr/bin:/sbin:/bin",
		"-w", "/workspace"}
	if d.Network == "" {
		args = append(args, "--network", "none")
	} else {
		// --dns 127.0.0.1: nothing listens there, so Docker's embedded resolver can't
		// forward lookups out (on an internal network it otherwise would: a DNS channel).
		args = append(args, "--network", d.Network, "--dns", "127.0.0.1",
			"-v", d.CADir+":/etc/cubicle:ro")
		for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
			args = append(args, "-e", k+"="+d.Proxy)
		}
		for _, k := range []string{"SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "PIP_CERT", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO"} {
			args = append(args, "-e", k+"=/etc/cubicle/ca-bundle.pem")
		}
		args = append(args, "-e", "NODE_EXTRA_CA_CERTS=/etc/cubicle/cubicle-ca.pem")
	}
	args = append(args, tmp("/tmp", "1g")...)
	args = append(args, tmp("/home/agent", "2g")...)
	args = append(args, tmp("/workspace", "4g")...)
	args = append(args, d.Image, "sleep", "infinity")
	if _, err := d.get(ctx, args...); err != nil {
		return "", err
	}
	return id, nil
}

const probeDNS = `import socket,sys
try: socket.getaddrinfo(sys.argv[1], 443)
except Exception: sys.exit(1)`

// WaitIsolated confirms from inside the guest that it can neither connect out directly
// (only through the proxy) nor resolve names.
func (d Docker) WaitIsolated(ctx context.Context, pod string) error {
	r, err := d.run(ctx, nil, "exec", pod, "python3", "-c", probeTCP, "1.1.1.1", "443", "1")
	if err != nil {
		return err
	}
	if r.ExitCode == 0 {
		return fmt.Errorf("sandbox %s can reach the internet directly; refusing to hand it out", pod)
	}
	if r, err = d.run(ctx, nil, "exec", pod, "python3", "-c", probeDNS, "pypi.org"); err != nil {
		return err
	}
	if r.ExitCode == 0 {
		return fmt.Errorf("sandbox %s can resolve external names; refusing to hand it out", pod)
	}
	return nil
}

// PodIP is the sandbox's address on the proxy network: the proxy's identity for it.
func (d Docker) PodIP(ctx context.Context, pod string) (string, error) {
	if d.Network == "" {
		return "", errors.New("docker backend: no proxy network configured")
	}
	return d.get(ctx, "inspect", "-f", `{{(index .NetworkSettings.Networks "`+d.Network+`").IPAddress}}`, pod)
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
	return d.Release(ctx, pod) // the container is the pod: removing it kills it; gone counts as done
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
	return parseSnapshot(r, err)
}
