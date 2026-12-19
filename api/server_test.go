package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

// fake is a Backend whose failures each test sets.
type fake struct {
	mu       sync.Mutex
	files    map[string]FileInfo
	snapErr  error
	digests  []string // ExecArgs results in order: a 64-hex digest, or "" for a failure
	execs    []string
	killErr  error
	kills    int
	released int
	execCode int
}

func (f *fake) Claim(ctx context.Context, id string) (string, error)  { return "pod-" + id, nil }
func (f *fake) WaitIsolated(ctx context.Context, pod string) error    { return nil }
func (f *fake) PodIP(ctx context.Context, pod string) (string, error) { return "", nil }
func (f *fake) WriteFile(context.Context, string, string, io.Reader) (ExecResult, error) {
	return ExecResult{}, nil
}
func (f *fake) ReadFile(context.Context, string, string) (ExecResult, error) {
	return ExecResult{}, nil
}

func (f *fake) Exec(ctx context.Context, pod, cmd string) (ExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, cmd)
	return ExecResult{ExitCode: f.execCode, Stdout: "out"}, nil
}

func (f *fake) ExecArgs(ctx context.Context, pod string, args ...string) (ExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.digests) == 0 {
		return ExecResult{}, errors.New("no digest scripted")
	}
	d := f.digests[0]
	f.digests = f.digests[1:]
	if d == "" {
		return ExecResult{ExitCode: 1, Stderr: "sh: cd: can't cd"}, nil
	}
	return ExecResult{Stdout: d + "\n"}, nil
}

func (f *fake) Kill(ctx context.Context, pod string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kills++
	return f.killErr
}

func (f *fake) Release(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released++
	return nil
}

func (f *fake) Snapshot(ctx context.Context, pod string) (map[string]FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.snapErr != nil {
		return nil, f.snapErr
	}
	m := map[string]FileInfo{}
	for k, v := range f.files {
		m[k] = v
	}
	return m, nil
}

func (f *fake) set(fn func(f *fake)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func testServer(t *testing.T, b Backend) (*Server, func(method, path, body string) (int, string)) {
	t.Helper()
	rec, err := audit.NewRecorder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{kube: b, key: "k", rec: rec,
		pods: map[string]string{}, snap: map[string]map[string]FileInfo{}, smu: map[string]*sync.Mutex{},
		ips: map[string]string{}, netCur: map[string]NetCursor{}, snapAt: map[string]time.Time{}, pols: map[string]EgressPolicy{},
		revoked: map[string]bool{}, egress: &Egress{}}
	h := s.routes()
	do := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-API-Key", "k")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	return s, do
}

func create(t *testing.T, do func(string, string, string) (int, string)) string {
	t.Helper()
	code, body := do("POST", "/sandboxes", "")
	var r struct{ ID string }
	json.Unmarshal([]byte(body), &r)
	if code != http.StatusCreated || r.ID == "" {
		t.Fatalf("create: %d %s", code, body)
	}
	return r.ID
}

func events(t *testing.T, s *Server, id string) []audit.Event {
	t.Helper()
	evs, err := audit.Read(s.rec.Path(id))
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func receiptOf(t *testing.T, do func(string, string, string) (int, string), id string) receipt.Receipt {
	t.Helper()
	code, body := do("GET", "/sandboxes/"+id+"/receipt", "")
	var r receipt.Receipt
	if code != http.StatusOK || json.Unmarshal([]byte(body), &r) != nil {
		t.Fatalf("receipt: %d %s", code, body)
	}
	return r
}

const manifest = `{"version": 1, "workdir": "/workspace", "checks": [{"name": "tests", "run": "python3 -m unittest"}]}`

var hexA, hexB = strings.Repeat("a", 64), strings.Repeat("b", 64)

// Review finding 1: acceptance needs both tree measurements.
func TestAcceptanceNeedsBothMeasurements(t *testing.T) {
	t.Run("before fails: no checks run", func(t *testing.T) {
		f := &fake{digests: []string{""}}
		s, do := testServer(t, f)
		id := create(t, do)
		if code, body := do("POST", "/sandboxes/"+id+"/accept", manifest); code != http.StatusBadGateway || strings.Contains(body, "VERIFIED") {
			t.Fatalf("%d %s", code, body)
		}
		if len(f.execs) != 0 {
			t.Fatalf("checks ran: %v", f.execs)
		}
		for _, e := range events(t, s, id) {
			if e.Type == "acceptance" {
				t.Fatal("acceptance recorded without a first measurement")
			}
		}
	})
	t.Run("after fails: recorded, never VERIFIED", func(t *testing.T) {
		f := &fake{digests: []string{hexA, ""}}
		_, do := testServer(t, f)
		id := create(t, do)
		if code, body := do("POST", "/sandboxes/"+id+"/accept", manifest); code != http.StatusBadGateway || strings.Contains(body, "VERIFIED") {
			t.Fatalf("%d %s", code, body)
		}
		if r := receiptOf(t, do, id); r.Verdict == receipt.Verified || r.Acceptance == nil || r.Acceptance.TreeAfter != "" {
			t.Fatalf("receipt after a failed second measurement: %s %+v", r.Verdict, r.Acceptance)
		}
	})
	t.Run("garbage digest output counts as a failure", func(t *testing.T) {
		f := &fake{digests: []string{"unavailable"}}
		_, do := testServer(t, f)
		id := create(t, do)
		if code, _ := do("POST", "/sandboxes/"+id+"/accept", manifest); code != http.StatusBadGateway {
			t.Fatalf("%d", code)
		}
	})
	t.Run("control: both measured", func(t *testing.T) {
		f := &fake{digests: []string{hexA, hexA}}
		_, do := testServer(t, f)
		id := create(t, do)
		code, body := do("POST", "/sandboxes/"+id+"/accept", manifest)
		if code != http.StatusOK || !strings.Contains(body, `"Verdict":"VERIFIED"`) {
			t.Fatalf("%d %s", code, body)
		}
		if f.execs[0] != "cd '/workspace' || exit 97; python3 -m unittest" {
			t.Fatalf("check command %q", f.execs[0])
		}
	})
	t.Run("checks changed the tree", func(t *testing.T) {
		f := &fake{digests: []string{hexA, hexB}}
		_, do := testServer(t, f)
		id := create(t, do)
		if _, body := do("POST", "/sandboxes/"+id+"/accept", manifest); !strings.Contains(body, `"Verdict":"FLAGGED"`) {
			t.Fatal(body)
		}
	})
}

// The generated commands, run by a real shell: a missing work dir fails every command of
// the check and the digest, instead of running them elsewhere.
func TestCheckAndDigestFailWithoutWorkdir(t *testing.T) {
	missing := t.TempDir() + "/gone"
	if err := exec.Command("sh", "-c", checkCommand(missing, "false; true")).Run(); err == nil {
		t.Fatal("a two-command check passed in a missing work dir")
	}
	if err := exec.Command("sh", "-c", checkCommand(t.TempDir(), "false; true")).Run(); err != nil {
		t.Fatalf("control: %v", err)
	}
	if err := exec.Command("sh", "-c", treeDigest, "_", missing).Run(); err == nil {
		t.Fatal("tree digest of a missing work dir succeeded")
	}
	out, err := exec.Command("sh", "-c", treeDigest, "_", t.TempDir()).Output()
	if err != nil || !hex64RE.MatchString(strings.TrimSpace(string(out))) {
		t.Fatalf("control digest: %v %q", err, out)
	}
}

// Review finding 3: a failed snapshot is not an empty filesystem.
func TestSnapshotFailureKeepsLastGood(t *testing.T) {
	f := &fake{files: map[string]FileInfo{"/workspace/a.py": {Size: 1, MTime: 1}}}
	s, do := testServer(t, f)
	id := create(t, do)
	f.set(func(f *fake) { f.snapErr = errors.New("exec failed") })
	if code, _ := do("POST", "/sandboxes/"+id+"/exec", `{"cmd": "true"}`); code != http.StatusOK {
		t.Fatalf("exec with a failing snapshot: %d", code)
	}
	for _, e := range events(t, s, id) {
		if e.Type == "file" {
			t.Fatalf("failed snapshot produced %+v", e)
		}
	}
	f.set(func(f *fake) { f.snapErr = nil; f.files["/workspace/a.py"] = FileInfo{Size: 2, MTime: 2} })
	do("POST", "/sandboxes/"+id+"/exec", `{"cmd": "true"}`)
	var got []string
	for _, e := range events(t, s, id) {
		if e.Type == "file" {
			got = append(got, e.Change+" "+e.Path)
		}
	}
	if strings.Join(got, ",") != "modified /workspace/a.py" {
		t.Fatalf("after recovery: %v", got)
	}
	// Acceptance refuses to start without a fresh snapshot.
	f.set(func(f *fake) { f.snapErr = errors.New("exec failed"); f.digests = []string{hexA, hexA} })
	if code, _ := do("POST", "/sandboxes/"+id+"/accept", manifest); code != http.StatusBadGateway {
		t.Fatalf("accept with a failing snapshot: %d", code)
	}
}

func TestSnapshotTruncationIsRecorded(t *testing.T) {
	f := &fake{digests: []string{hexA, hexA}}
	_, do := testServer(t, f)
	id := create(t, do)
	f.set(func(f *fake) { f.snapErr = errTruncated })
	do("POST", "/sandboxes/"+id+"/exec", `{"cmd": "true"}`)
	f.set(func(f *fake) { f.snapErr = nil })
	do("POST", "/sandboxes/"+id+"/accept", manifest)
	r := receiptOf(t, do, id)
	if r.Verdict == receipt.Verified || len(r.Incomplete) != 1 || !strings.Contains(r.Incomplete[0], "over 5000 files") {
		t.Fatalf("%s %v", r.Verdict, r.Incomplete)
	}
}

func TestParseSnapshot(t *testing.T) {
	if _, err := parseSnapshot(ExecResult{ExitCode: 1, Stderr: "Error: No such container"}, nil); err == nil {
		t.Fatal("a failed exec parsed as an empty filesystem")
	}
	if _, err := parseSnapshot(ExecResult{}, errors.New("transport")); err == nil {
		t.Fatal("transport error ignored")
	}
	line := "1\t1.5\t/workspace/f\x00"
	if m, err := parseSnapshot(ExecResult{Stdout: strings.Repeat(line, snapshotMax)}, nil); err != nil || len(m) != 1 {
		t.Fatalf("%d lines: %v", snapshotMax, err)
	}
	if _, err := parseSnapshot(ExecResult{Stdout: strings.Repeat(line, snapshotMax+1)}, nil); !errors.Is(err, errTruncated) {
		t.Fatalf("%d lines: %v", snapshotMax+1, err)
	}
	if m, err := parseSnapshot(ExecResult{}, nil); err != nil || len(m) != 0 {
		t.Fatalf("empty guest: %v", err)
	}
	odd := "2\t3.5\t/workspace/a\tb.txt\x004\t5\t/workspace/new\nline\x00"
	if m, err := parseSnapshot(ExecResult{Stdout: odd}, nil); err != nil || m["/workspace/a\tb.txt"].Size != 2 || m["/workspace/new\nline"].Size != 4 {
		t.Fatalf("unusual filenames: %v %v", m, err)
	}
	if _, err := parseSnapshot(ExecResult{Stdout: "/workspace/f\t1\n"}, nil); err == nil {
		t.Fatal("unreadable record skipped")
	}
}

// Review finding 2: a failed kill keeps the sandbox for a retry and blocks everything else.
func TestRevokeKillFailure(t *testing.T) {
	f := &fake{killErr: errors.New("kubectl: connection refused")}
	s, do := testServer(t, f)
	id := create(t, do)
	if code, body := do("POST", "/sandboxes/"+id+"/revoke", ""); code != http.StatusBadGateway || strings.Contains(body, "killed_ms") {
		t.Fatalf("revoke with a failed kill: %d %s", code, body)
	}
	if code, _ := do("POST", "/sandboxes/"+id+"/exec", `{"cmd": "true"}`); code != http.StatusConflict {
		t.Fatalf("exec on a revoked sandbox: %d", code)
	}
	if r := receiptOf(t, do, id); r.Revoke == nil || !r.Revoke.KillUnconfirmed || !strings.Contains(r.Text(), "pod kill NOT confirmed") {
		t.Fatalf("receipt: %+v", r.Revoke)
	}
	f.set(func(f *fake) { f.killErr = nil })
	if code, body := do("POST", "/sandboxes/"+id+"/revoke", ""); code != http.StatusOK || !strings.Contains(body, "killed_ms") {
		t.Fatalf("retry: %d %s", code, body)
	}
	if code, _ := do("POST", "/sandboxes/"+id+"/exec", `{"cmd": "true"}`); code != http.StatusNotFound {
		t.Fatalf("exec after a confirmed revoke: %d", code)
	}
	if r := receiptOf(t, do, id); r.Revoke.KillUnconfirmed {
		t.Fatal("confirmed kill still shown as unconfirmed")
	}
	n := 0
	for _, e := range events(t, s, id) {
		if e.Type == "revoke" {
			n++
		}
	}
	if n != 2 || f.kills != 2 || f.released != 1 {
		t.Fatalf("revoke events %d, kills %d, releases %d", n, f.kills, f.released)
	}
}

// Review finding 4: a request whose evidence can't be written fails, and the log notes the gap.
func TestAuditWriteFailureFailsTheRequest(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	f := &fake{}
	s, do := testServer(t, f)
	id := create(t, do)
	os.Chmod(s.rec.Path(id), 0o444)
	code, body := do("POST", "/sandboxes/"+id+"/exec", `{"cmd": "true"}`)
	os.Chmod(s.rec.Path(id), 0o644)
	if code != http.StatusInternalServerError || strings.Contains(body, `"Stdout"`) || strings.Contains(body, "permission") {
		t.Fatalf("exec with an unwritable log: %d %s", code, body)
	}
	if code, _ := do("POST", "/sandboxes/"+id+"/exec", `{"cmd": "true"}`); code != http.StatusOK {
		t.Fatalf("after recovery: %d", code)
	}
	// A file change whose event can't be written is found again by the next snapshot.
	f.set(func(f *fake) { f.files = map[string]FileInfo{"/workspace/new.py": {Size: 3, MTime: 3}} })
	os.Chmod(s.rec.Path(id), 0o444)
	code, _ = do("PUT", "/sandboxes/"+id+"/files?path=/workspace/new.py", "x")
	os.Chmod(s.rec.Path(id), 0o644)
	if code != http.StatusInternalServerError {
		t.Fatalf("write with an unwritable log: %d", code)
	}
	do("POST", "/sandboxes/"+id+"/exec", `{"cmd": "true"}`)
	found := false
	for _, e := range events(t, s, id) {
		found = found || (e.Type == "file" && e.Path == "/workspace/new.py")
	}
	if !found {
		t.Fatal("file change lost after a failed write")
	}
	r := receiptOf(t, do, id)
	if r.Verdict == receipt.Verified || len(r.Incomplete) != 2 {
		t.Fatalf("receipt after lost events: %s %v", r.Verdict, r.Incomplete)
	}
	// A sandbox whose start can't be recorded is never handed out, and is released.
	os.Chmod(s.rec.Dir, 0o555)
	defer os.Chmod(s.rec.Dir, 0o755)
	if code, _ := do("POST", "/sandboxes", ""); code != http.StatusInternalServerError || f.released != 1 || len(s.pods) != 1 {
		t.Fatalf("create with an unwritable log dir: %d, released %d, pods %d", code, f.released, len(s.pods))
	}
}

func TestReceiptStatusCodes(t *testing.T) {
	_, do := testServer(t, &fake{})
	if code, _ := do("GET", "/sandboxes/sbx-missing/receipt", ""); code != http.StatusNotFound {
		t.Fatalf("missing log: %d", code)
	}
}

// Review T7: the bundle's JSON and text come from one build of the receipt.
func TestReceiptBundle(t *testing.T) {
	_, do := testServer(t, &fake{})
	id := create(t, do)
	code, body := do("GET", "/sandboxes/"+id+"/receipt?format=bundle&claim=All+tests+pass", "")
	var b struct {
		Receipt receipt.Receipt
		Text    string
	}
	if err := json.Unmarshal([]byte(body), &b); code != http.StatusOK || err != nil {
		t.Fatalf("%d %v %s", code, err, body)
	}
	if b.Receipt.Sandbox != id || b.Text != b.Receipt.Text() || !strings.Contains(b.Text, string(b.Receipt.Verdict)) {
		t.Fatalf("bundle disagrees: %s / %q", b.Receipt.Verdict, b.Text)
	}
}
