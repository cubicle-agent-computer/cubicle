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

// Kube talks to the cluster through kubectl. v0 keeps zero Go dependencies;
// it sits behind this type so client-go can replace it without touching the API.
type Kube struct {
	Namespace string
	Pool      string
}

type ExecResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
	Millis   int64  `json:"duration_ms"`
}

func (k Kube) run(ctx context.Context, stdin io.Reader, args ...string) (ExecResult, error) {
	start := time.Now()
	cmd := exec.CommandContext(ctx, "kubectl", append([]string{"-n", k.Namespace}, args...)...)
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

func (k Kube) get(ctx context.Context, args ...string) (string, error) {
	r, err := k.run(ctx, nil, args...)
	if err == nil && r.ExitCode != 0 {
		err = fmt.Errorf("kubectl %s: %s", strings.Join(args, " "), strings.TrimSpace(r.Stderr))
	}
	return strings.TrimSpace(r.Stdout), err
}

// Claim takes a sandbox from the warm pool and returns its pod name.
func (k Kube) Claim(ctx context.Context, id string) (string, error) {
	claim := fmt.Sprintf(`apiVersion: extensions.agents.x-k8s.io/v1beta1
kind: SandboxClaim
metadata: {name: %s, labels: {cubicle.dev/managed: "true"}}
spec: {warmPoolRef: {name: %s}}
`, id, k.Pool)
	if r, err := k.run(ctx, strings.NewReader(claim), "apply", "-f", "-"); err != nil || r.ExitCode != 0 {
		return "", fmt.Errorf("claim: %v %s", err, r.Stderr)
	}
	if _, err := k.get(ctx, "wait", "sandboxclaim/"+id, "--for=condition=Ready", "--timeout=120s"); err != nil {
		return "", err
	}
	sb, err := k.get(ctx, "get", "sandboxclaim", id, "-o", "jsonpath={.status.sandbox.name}")
	if err != nil || sb == "" {
		return "", fmt.Errorf("claim %s has no sandbox: %v", id, err)
	}
	sel, err := k.get(ctx, "get", "sandbox", sb, "-o", "jsonpath={.status.selector}")
	if err != nil {
		return "", err
	}
	return k.get(ctx, "get", "pod", "-l", sel, "-o", "jsonpath={.items[0].metadata.name}")
}

const probeTCP = `import socket,sys
s=socket.socket(); s.settimeout(float(sys.argv[3]) if len(sys.argv) > 3 else 2)
try: s.connect((sys.argv[1], int(sys.argv[2])))
except Exception: sys.exit(1)`

// WaitIsolated blocks until an in-guest probe to the Kubernetes API fails, so a sandbox
// is never handed out before the namespace default-deny is enforced (it lags pod Ready).
// A dropped packet only shows as a timeout; the in-cluster API answers in milliseconds
// when reachable, so 0.5 s is a safe bound. The escape suite (E07) checks this independently.
func (k Kube) WaitIsolated(ctx context.Context, pod string) error {
	api, err := k.get(ctx, "-n", "default", "get", "svc", "kubernetes", "-o", "jsonpath={.spec.clusterIP}")
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		r, err := k.run(ctx, nil, "exec", pod, "--", "python3", "-c", probeTCP, api, "443", "0.5")
		if err != nil {
			return err
		}
		if r.ExitCode != 0 {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("network deny not in force on %s after 30s", pod)
}

func (k Kube) PodIP(ctx context.Context, pod string) (string, error) {
	return k.get(ctx, "get", "pod", pod, "-o", "jsonpath={.status.podIP}")
}

func (k Kube) Exec(ctx context.Context, pod, cmd string) (ExecResult, error) {
	r, err := k.run(ctx, nil, "exec", pod, "--", "sh", "-c", cmd)
	// kubectl's own note, not the command's output: the exit code is returned separately.
	r.Stderr = strings.TrimSuffix(r.Stderr, fmt.Sprintf("command terminated with exit code %d\n", r.ExitCode))
	return r, err
}

func (k Kube) ExecArgs(ctx context.Context, pod string, args ...string) (ExecResult, error) {
	return k.run(ctx, nil, append([]string{"exec", pod, "--"}, args...)...)
}

func (k Kube) WriteFile(ctx context.Context, pod, path string, data io.Reader) (ExecResult, error) {
	// Create missing parent directories, as an agent expects (reported by Claude Code in the demo).
	return k.run(ctx, data, "exec", "-i", pod, "--", "sh", "-c", `mkdir -p "$(dirname "$1")" && cat > "$1"`, "_", path)
}

func (k Kube) ReadFile(ctx context.Context, pod, path string) (ExecResult, error) {
	return k.run(ctx, nil, "exec", pod, "--", "cat", path)
}

// Kill force-deletes the pod now (no grace period); used by revoke.
func (k Kube) Kill(ctx context.Context, pod string) error {
	_, err := k.get(ctx, "delete", "pod", pod, "--grace-period=0", "--force", "--wait=false", "--ignore-not-found") // a retry finds it gone
	return err
}

func (k Kube) Release(ctx context.Context, id string) error {
	_, err := k.get(ctx, "delete", "sandboxclaim", id, "--wait=false", "--ignore-not-found")
	return err
}

// FileInfo is one entry of a guest filesystem snapshot.
type FileInfo struct {
	Size  int64
	MTime float64 // seconds since epoch, from the guest
}

// Snapshot lists files under the agent-writable dirs. Diffing two snapshots gives file
// events for everything a command changed, including changes made by scripts and subprocesses.
func (k Kube) Snapshot(ctx context.Context, pod string) (map[string]FileInfo, error) {
	r, err := k.run(ctx, nil, "exec", pod, "--", "sh", "-c", snapshotCmd)
	return parseSnapshot(r, err)
}

// snapshotMax is the most files a snapshot lists. The command prints one more line so a
// longer list is detected, never silently cut.
const snapshotMax = 5000

// Records are "size\tmtime\tpath" ending in NUL, so a path may hold tabs or newlines.
// Only existing dirs are searched; any other find failure (unreadable dir, I/O error)
// exits 3 with find's messages, so a partial walk is never read as a complete one.
// 141 is find killed by SIGPIPE after head stopped reading: the extra record reports that.
// A nonzero exit otherwise means the exec failed: the guest is gone or unreachable, not empty.
const snapshotCmd = `set --
for d in /tmp /home /workspace; do [ -d "$d" ] && set -- "$@" "$d"; done
[ $# -gt 0 ] || exit 0
exec 3>&1
st=$( { { find "$@" -xdev -type f -printf '%s\t%T@\t%p\0'; echo $? >&4; } | head -z -n 5001 >&3; } 4>&1 )
[ "$st" = 0 ] || [ "$st" = 141 ] || { echo "find exited $st" >&2; exit 3; }`

var errTruncated = fmt.Errorf("file list over %d files: file changes are not tracked past this point", snapshotMax)

func parseSnapshot(r ExecResult, err error) (map[string]FileInfo, error) {
	if err != nil {
		return nil, err
	}
	if r.ExitCode != 0 {
		return nil, fmt.Errorf("snapshot exited %d: %.200s", r.ExitCode, strings.TrimSpace(r.Stderr))
	}
	m := map[string]FileInfo{}
	out := strings.TrimSuffix(r.Stdout, "\x00")
	if out == "" {
		return m, nil
	}
	recs := strings.Split(out, "\x00")
	if len(recs) > snapshotMax {
		return nil, errTruncated
	}
	for _, rec := range recs {
		var fi FileInfo
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 || parts[2] == "" {
			return nil, fmt.Errorf("snapshot record unreadable: %.200q", rec)
		}
		if _, err := fmt.Sscan(parts[0], &fi.Size); err != nil {
			return nil, fmt.Errorf("snapshot size of %q: %v", parts[2], err)
		}
		if _, err := fmt.Sscan(parts[1], &fi.MTime); err != nil {
			return nil, fmt.Errorf("snapshot mtime of %q: %v", parts[2], err)
		}
		m[parts[2]] = fi
	}
	return m, nil
}
