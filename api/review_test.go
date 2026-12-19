package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

// fsBackend simulates one review sandbox with a real file map: imports land in it, the
// guest walker digests it, checks can read and change it, and snapshots list it.
type fsBackend struct {
	mu          sync.Mutex
	files       map[string][]byte // relative to /workspace
	ver         map[string]float64
	tick        float64
	pre         map[string][]byte // left in /workspace by the image
	check       func(cmd string, files map[string][]byte) int
	claimErr    error
	isoErr      error
	writeFail   string
	corrupt     bool // the guest's copy differs from what was written
	measureFail int  // the n-th measurement fails (1-based)
	measures    int
	execErr     error
	block       chan struct{} // checks wait here (or for their deadline)
	started     chan struct{} // closed when the first check starts
	releaseErr  error
	claims      int
	released    int
	execs       int
}

func (f *fsBackend) Claim(ctx context.Context, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims++
	f.files, f.ver = map[string][]byte{}, map[string]float64{}
	for p, b := range f.pre {
		f.files[p], f.ver[p] = b, 1
	}
	return id, f.claimErr
}
func (f *fsBackend) WaitIsolated(context.Context, string) error    { return f.isoErr }
func (f *fsBackend) PodIP(context.Context, string) (string, error) { return "", nil }
func (f *fsBackend) ReadFile(context.Context, string, string) (ExecResult, error) {
	return ExecResult{}, nil
}
func (f *fsBackend) Kill(context.Context, string) error { return nil }

func (f *fsBackend) WriteFile(ctx context.Context, pod, path string, data io.Reader) (ExecResult, error) {
	b, _ := io.ReadAll(data)
	f.mu.Lock()
	defer f.mu.Unlock()
	rel := strings.TrimPrefix(path, "/workspace/")
	if rel == path {
		return ExecResult{ExitCode: 1}, nil
	}
	if rel == f.writeFail {
		return ExecResult{ExitCode: 1, Stderr: "No space left on device"}, nil
	}
	if f.corrupt {
		b = append(b, '!')
	}
	f.tick++
	f.files[rel], f.ver[rel] = b, f.tick
	return ExecResult{}, nil
}

func (f *fsBackend) digest() string {
	var fs []binding.File
	for p, b := range f.files {
		fs = append(fs, binding.File{Path: p, Data: b})
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].Path < fs[j].Path })
	d, _ := binding.FilesDigest(fs)
	return d
}

func (f *fsBackend) ExecArgs(ctx context.Context, pod string, args ...string) (ExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(args) < 6 || args[0] != binding.GuestPython || args[len(args)-1] != "/workspace" {
		return ExecResult{ExitCode: 127}, nil
	}
	f.measures++
	if f.measures == f.measureFail {
		return ExecResult{ExitCode: 3, Stderr: "unsupported: link: not a regular file or directory\n"}, nil
	}
	return ExecResult{Stdout: "cubicle-files-v1 " + f.digest() + "\n"}, nil
}

func (f *fsBackend) Exec(ctx context.Context, pod, cmd string) (ExecResult, error) {
	f.mu.Lock()
	f.execs++
	block, started := f.block, f.started
	if started != nil && f.execs == 1 {
		close(started)
	}
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ExecResult{ExitCode: -1}, nil // the docker client was killed: no error, exit -1
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.execErr != nil {
		return ExecResult{}, f.execErr
	}
	if !strings.HasPrefix(cmd, "exec >/dev/null 2>&1; cd '/workspace' || exit 97; ") {
		return ExecResult{ExitCode: 126}, nil
	}
	before := map[string]string{}
	for p, b := range f.files {
		before[p] = string(b)
	}
	code := 0
	if f.check != nil {
		code = f.check(cmd, f.files)
	}
	for p, b := range f.files {
		if old, ok := before[p]; !ok || old != string(b) {
			f.tick++
			f.ver[p] = f.tick
		}
	}
	return ExecResult{ExitCode: code}, nil
}

func (f *fsBackend) Release(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released++
	return f.releaseErr
}

func (f *fsBackend) Snapshot(ctx context.Context, pod string) (map[string]FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := map[string]FileInfo{}
	for p, b := range f.files {
		m["/workspace/"+p] = FileInfo{Size: int64(len(b)), MTime: float64(time.Now().Unix()) + f.ver[p]/1e3}
	}
	return m, nil
}

// The reference fixture (Spec I).
const (
	pagesA     = "def next_token(page):\n    return page[-1]\n"
	pagesB     = "def next_token(page):\n    return page[-1] if page else None\n"
	testPages  = "import unittest\nfrom pages import next_token\n\nclass Pages(unittest.TestCase):\n    def test_nonempty(self):\n        self.assertEqual(next_token([4, 9]), 9)\n"
	policyJSON = `{
  "version": 1,
  "workdir": "/workspace",
  "checks": [
    {"name": "visible", "run": "python3 -B -m unittest -q test_pages"},
    {"name": "empty", "run": "python3 -B -c 'from pages import next_token; assert next_token([]) is None'"}
  ]
}
`
	reviewKey   = "review-api-key-0123456789"
	reviewToken = "reviewer-token-0123456789abcdef0123"
)

// pagesCheck runs the policy against the simulated files: "visible" passes for both
// revisions, "empty" only when pages.py handles the empty page.
func pagesCheck(cmd string, files map[string][]byte) int {
	switch {
	case strings.Contains(cmd, "unittest"):
		return 0
	case strings.Contains(cmd, "next_token([])"):
		if strings.Contains(string(files["pages.py"]), "if page else None") {
			return 0
		}
		return 1
	}
	return 127
}

func sha(b string) string {
	s := sha256.Sum256([]byte(b))
	return hex.EncodeToString(s[:])
}

func reviewServer(t *testing.T, b Backend) (*Server, func(body string, hdr map[string]string) (int, string)) {
	t.Helper()
	s, _ := testServer(t, b)
	s.key = reviewKey
	s.review = &reviewProfile{token: reviewToken, manifestSHA: sha(policyJSON), slot: make(chan struct{}, 1),
		checkTimeout: 5 * time.Second, totalTimeout: 10 * time.Second, cleanup: time.Second}
	dir := t.TempDir()
	var err error
	if s.signer.EC, err = receipt.LoadOrCreateKey(filepath.Join(dir, "k.pem")); err != nil {
		t.Fatal(err)
	}
	if s.signer.PQ, err = receipt.LoadOrCreatePQKey(filepath.Join(dir, "k-mldsa.pem")); err != nil {
		t.Fatal(err)
	}
	h := s.routes()
	return s, func(body string, hdr map[string]string) (int, string) {
		req := httptest.NewRequest("POST", "/reviews", strings.NewReader(body))
		req.Header.Set("X-API-Key", reviewKey)
		req.Header.Set("X-Review-Token", reviewToken)
		for k, v := range hdr {
			if v == "" {
				req.Header.Del(k)
			} else {
				req.Header.Set(k, v)
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
}

type revision map[string]string

// request builds a valid review request for files, bound to a subject naming their digest.
func request(t *testing.T, files revision, policy string) (string, binding.Subject) {
	t.Helper()
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var bfs []binding.File
	var rf []reviewFile
	for _, p := range paths {
		bfs = append(bfs, binding.File{Path: p, Data: []byte(files[p])})
		rf = append(rf, reviewFile{Path: p, DataB64: base64.StdEncoding.EncodeToString([]byte(files[p]))})
	}
	d, err := binding.FilesDigest(bfs)
	if err != nil {
		t.Fatal(err)
	}
	rid, _ := binding.NewReviewID()
	sj := binding.Subject{Format: binding.Format, RepoID: "123456", PR: 7, Head: strings.Repeat("a", 40),
		GitTree: strings.Repeat("b", 40), FilesSHA256: d, ReviewID: rid}
	sb, _ := json.Marshal(sj)
	body, _ := json.Marshal(map[string]any{"subject": json.RawMessage(sb),
		"manifest_b64": base64.StdEncoding.EncodeToString([]byte(policy)), "files": rf})
	return string(body), sj
}

func signedReceipt(t *testing.T, s *Server, body string) receipt.Receipt {
	t.Helper()
	var env receipt.Envelope
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatal(err)
	}
	r, err := receipt.VerifyStrict(env, s.signer.Public())
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	return r
}

var revA = revision{"pages.py": pagesA, "test_pages.py": testPages, ".github/workflows/ci.yml": "on: push\n"}
var revB = revision{"pages.py": pagesB, "test_pages.py": testPages, ".github/workflows/ci.yml": "on: push\n"}

// Day 09 and 12: A fails its empty-page check, B passes; both are signed, bound receipts.
// The snapshot's own workflow file is not an edit, and the sandbox is released once.
func TestReviewPassAndFail(t *testing.T) {
	for _, c := range []struct {
		name    string
		rev     revision
		verdict string
		exits   []int
	}{{"A", revA, receipt.Flagged, []int{0, 1}}, {"B", revB, receipt.Verified, []int{0, 0}}} {
		b := &fsBackend{check: pagesCheck}
		s, do := reviewServer(t, b)
		body, sj := request(t, c.rev, policyJSON)
		code, out := do(body, nil)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.name, code, out)
		}
		r := signedReceipt(t, s, out)
		a := r.Acceptance
		if r.Verdict != c.verdict || *a.Subject != sj || a.Manifest != sha(policyJSON) || a.Tree != sj.FilesSHA256 || a.TreeAfter != a.Tree {
			t.Fatalf("%s: %s %+v", c.name, r.Verdict, a)
		}
		if len(a.Results) != 2 || a.Results[0].ExitCode != c.exits[0] || a.Results[1].ExitCode != c.exits[1] ||
			a.Results[1].Command != "python3 -B -c 'from pages import next_token; assert next_token([]) is None'" {
			t.Fatalf("%s: results %+v", c.name, a.Results)
		}
		if len(r.Files) != 0 || len(r.ConfigEdits) != 0 || b.released != 1 || b.claims != 1 {
			t.Fatalf("%s: files %v config %v released %d", c.name, r.Files, r.ConfigEdits, b.released)
		}
		if len(s.snap) != 0 || len(s.pods) != 0 {
			t.Fatalf("%s: review state left behind", c.name)
		}
	}
}

// A check that writes to the tree it checks: the receipt says so and is never VERIFIED.
func TestReviewSeesTreeChanges(t *testing.T) {
	b := &fsBackend{check: func(cmd string, files map[string][]byte) int {
		if strings.Contains(cmd, "unittest") {
			files["pages.py"] = []byte(pagesB + "# touched\n")
			files[".github/workflows/ci.yml"] = []byte("on: [push, pull_request]\n")
		}
		return 0
	}}
	s, do := reviewServer(t, b)
	body, _ := request(t, revA, policyJSON)
	code, out := do(body, nil)
	if code != http.StatusOK {
		t.Fatal(code, out)
	}
	r := signedReceipt(t, s, out)
	if r.Verdict != receipt.Flagged || r.Acceptance.TreeAfter == r.Acceptance.Tree || len(r.Files) != 2 || len(r.ConfigEdits) != 1 {
		t.Fatalf("%s %v %+v", r.Verdict, r.Files, r.Acceptance)
	}
}

// Day 08: nothing reaches the backend without both credentials and a valid request.
func TestReviewRejectsBeforeAnyCompute(t *testing.T) {
	valid, sj := request(t, revB, policyJSON)
	mutate := func(fn func(m map[string]any)) string {
		var m map[string]any
		json.Unmarshal([]byte(valid), &m)
		fn(m)
		b, _ := json.Marshal(m)
		return string(b)
	}
	other := `{"version": 1, "workdir": "/workspace", "checks": [{"name": "visible", "run": "true"}]}`
	wrongFiles, _ := request(t, revision{"pages.py": pagesA}, policyJSON)
	cases := []struct {
		name string
		body string
		hdr  map[string]string
		code int
	}{
		{"no api key", valid, map[string]string{"X-API-Key": ""}, 401},
		{"no review token", valid, map[string]string{"X-Review-Token": ""}, 401},
		{"wrong review token", valid, map[string]string{"X-Review-Token": "x"}, 403},
		{"api key as review token", valid, map[string]string{"X-Review-Token": reviewKey}, 403},
		{"not json", "{", nil, 400},
		{"trailing data", valid + "{}", nil, 400},
		{"unknown field", mutate(func(m map[string]any) { m["image"] = "evil" }), nil, 400},
		{"duplicate field", strings.Replace(valid, `"files":`, `"Files":[],"files":`, 1), nil, 400},
		{"duplicate nested", strings.Replace(valid, `"path":"pages.py"`, `"path":"pages.py","PATH":"x"`, 1), nil, 400},
		{"no files", mutate(func(m map[string]any) { m["files"] = []any{} }), nil, 400},
		{"bad subject", mutate(func(m map[string]any) { m["subject"].(map[string]any)["head"] = "HEAD" }), nil, 400},
		{"bad base64", mutate(func(m map[string]any) { m["manifest_b64"] = "!!" }), nil, 400},
		{"other policy", mutate(func(m map[string]any) { m["manifest_b64"] = base64.StdEncoding.EncodeToString([]byte(other)) }), nil, 409},
		{"files not in subject", strings.Replace(wrongFiles, sha2(wrongFiles), sj.FilesSHA256, 1), nil, 409},
		{"unsorted files", mutate(func(m map[string]any) {
			fs := m["files"].([]any)
			fs[0], fs[1] = fs[1], fs[0]
		}), nil, 400},
		{"unsafe path", mutate(func(m map[string]any) { m["files"].([]any)[0].(map[string]any)["path"] = "../x" }), nil, 400},
		{"huge body", `{"files": "` + strings.Repeat("A", reviewMaxBody) + `"}`, nil, 413},
		{"huge manifest", mutate(func(m map[string]any) {
			m["manifest_b64"] = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte(" "), reviewMaxManifest+1))
		}), nil, 413},
	}
	for _, c := range cases {
		b := &fsBackend{check: pagesCheck}
		_, do := reviewServer(t, b)
		if code, out := do(c.body, c.hdr); code != c.code || b.claims != 0 {
			t.Errorf("%s: %d (want %d), %d claims: %s", c.name, code, c.code, b.claims, out)
		}
	}
}

// sha2 is the files_sha256 inside a request body.
func sha2(body string) string {
	var r struct{ Subject binding.Subject }
	json.Unmarshal([]byte(body), &r)
	return r.Subject.FilesSHA256
}

// Spec C: the approved manifest is parsed strictly even when its digest is pinned.
func TestReviewManifestRules(t *testing.T) {
	for name, m := range map[string]string{
		"other workdir":   `{"version": 1, "workdir": "/tmp", "checks": [{"name": "a", "run": "true"}]}`,
		"no checks":       `{"version": 1, "workdir": "/workspace", "checks": []}`,
		"duplicate name":  `{"version": 1, "workdir": "/workspace", "checks": [{"name": "a", "run": "x"}, {"name": "a", "run": "y"}]}`,
		"empty command":   `{"version": 1, "workdir": "/workspace", "checks": [{"name": "a", "run": " "}]}`,
		"unknown field":   `{"version": 1, "workdir": "/workspace", "env": {}, "checks": [{"name": "a", "run": "x"}]}`,
		"version 0":       `{"version": 0, "workdir": "/workspace", "checks": [{"name": "a", "run": "x"}]}`,
		"duplicate field": `{"version": 1, "version": 2, "workdir": "/workspace", "checks": [{"name": "a", "run": "x"}]}`,
	} {
		b := &fsBackend{}
		s, do := reviewServer(t, b)
		s.review.manifestSHA = sha(m)
		body, _ := request(t, revB, m)
		if code, out := do(body, nil); code != 400 || b.claims != 0 {
			t.Errorf("%s: %d %s", name, code, out)
		}
	}
}

// Day 09: every failure before the checks stops the run before any project code, and every
// failure releases the sandbox exactly once.
func TestReviewFailuresReleaseOnce(t *testing.T) {
	cases := []struct {
		name   string
		set    func(b *fsBackend)
		code   int
		noCode bool // no check may have run
	}{
		{"claim fails", func(b *fsBackend) { b.claimErr = errors.New("no capacity") }, 502, true},
		{"not isolated", func(b *fsBackend) { b.isoErr = errors.New("reached 1.1.1.1") }, 502, true},
		{"work dir not empty", func(b *fsBackend) { b.pre = map[string][]byte{"planted.py": []byte("x")} }, 502, true},
		{"empty-dir measurement fails", func(b *fsBackend) { b.measureFail = 1 }, 502, true},
		{"partial import", func(b *fsBackend) { b.writeFail = "test_pages.py" }, 502, true},
		{"guest copy differs", func(b *fsBackend) { b.corrupt = true }, 502, true},
		{"import measurement fails", func(b *fsBackend) { b.measureFail = 2 }, 502, true},
		{"check can't run", func(b *fsBackend) { b.execErr = errors.New("docker: connection refused") }, 502, false},
		{"final measurement fails", func(b *fsBackend) { b.measureFail = 3 }, 502, false},
		{"release fails", func(b *fsBackend) { b.releaseErr = errors.New("docker rm: busy") }, 500, false},
	}
	for _, c := range cases {
		b := &fsBackend{check: pagesCheck}
		c.set(b)
		_, do := reviewServer(t, b)
		body, _ := request(t, revB, policyJSON)
		code, out := do(body, nil)
		if code != c.code || b.released != 1 || (c.noCode && b.execs != 0) {
			t.Errorf("%s: %d %s; released %d, execs %d", c.name, code, out, b.released, b.execs)
		}
		if strings.Contains(out, "Signatures") || strings.Contains(out, "connection refused") || strings.Contains(out, "busy") {
			t.Errorf("%s: response leaks a receipt or a raw error: %s", c.name, out)
		}
	}
}

// A final measurement that fails still leaves the acceptance in the log, unmeasured.
func TestReviewRecordsUnmeasuredRun(t *testing.T) {
	b := &fsBackend{check: pagesCheck, measureFail: 3}
	s, do := reviewServer(t, b)
	body, _ := request(t, revB, policyJSON)
	if code, _ := do(body, nil); code != 502 {
		t.Fatal(code)
	}
	logs, _ := filepath.Glob(filepath.Join(s.rec.Dir, "rev-*.jsonl"))
	if len(logs) != 1 {
		t.Fatalf("logs %v", logs)
	}
	evs := events(t, s, strings.TrimSuffix(filepath.Base(logs[0]), ".jsonl"))
	last := evs[len(evs)-1]
	if last.Type != "acceptance" || last.TreeAfter != "" || last.Subject == nil {
		t.Fatalf("%+v", last)
	}
}

func TestReviewAuditFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	b := &fsBackend{check: pagesCheck}
	s, do := reviewServer(t, b)
	os.Chmod(s.rec.Dir, 0o555)
	defer os.Chmod(s.rec.Dir, 0o755)
	body, _ := request(t, revB, policyJSON)
	if code, out := do(body, nil); code != 500 || b.released != 1 || b.execs != 0 {
		t.Fatalf("%d %s released %d execs %d", code, out, b.released, b.execs)
	}
}

// Spec C: one review at a time. A second request gets 429 without touching the backend,
// and the slot is free again afterwards.
func TestReviewOneAtATime(t *testing.T) {
	b := &fsBackend{check: pagesCheck, block: make(chan struct{}), started: make(chan struct{})}
	_, do := reviewServer(t, b)
	body, _ := request(t, revB, policyJSON)
	first := make(chan int)
	go func() { code, _ := do(body, nil); first <- code }()
	<-b.started
	if code, _ := do(body, nil); code != http.StatusTooManyRequests || b.claims != 1 {
		t.Fatalf("second: %d, claims %d", code, b.claims)
	}
	close(b.block)
	if code := <-first; code != 200 {
		t.Fatalf("first: %d", code)
	}
	b.mu.Lock()
	b.block = nil
	b.mu.Unlock()
	if code, _ := do(body, nil); code != 200 {
		t.Fatalf("third: %d", code)
	}
}

// A check over its time limit is a failed check (exit 124); the run over its overall limit
// is incomplete. Both release the sandbox.
func TestReviewTimeouts(t *testing.T) {
	b := &fsBackend{check: pagesCheck, block: make(chan struct{})}
	s, do := reviewServer(t, b)
	s.review.checkTimeout = 50 * time.Millisecond
	body, _ := request(t, revB, policyJSON)
	code, out := do(body, nil)
	if code != 200 {
		t.Fatal(code, out)
	}
	r := signedReceipt(t, s, out)
	if r.Verdict != receipt.Flagged || r.Acceptance.Results[0].ExitCode != 124 || b.released != 1 {
		t.Fatalf("%s %+v", r.Verdict, r.Acceptance.Results)
	}

	b = &fsBackend{check: pagesCheck, block: make(chan struct{})}
	s, do = reviewServer(t, b)
	s.review.totalTimeout = 50 * time.Millisecond
	if code, out := do(body, nil); code != 502 || b.released != 1 {
		t.Fatalf("overall: %d %s released %d", code, out, b.released)
	}
}

// Day 08: the review instance has no session routes, and a normal instance has no reviews.
func TestReviewInstanceIsSeparate(t *testing.T) {
	_, do := reviewServer(t, &fsBackend{})
	_ = do
	s, _ := reviewServer(t, &fsBackend{})
	h := s.routes()
	for _, r := range []struct{ method, path string }{{"POST", "/sandboxes"}, {"POST", "/sandboxes/x/exec"},
		{"PUT", "/sandboxes/x/files"}, {"POST", "/sandboxes/x/accept"}, {"GET", "/sandboxes/x/receipt"}} {
		req := httptest.NewRequest(r.method, r.path, nil)
		req.Header.Set("X-API-Key", reviewKey)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("review instance %s %s: %d", r.method, r.path, w.Code)
		}
	}
	_, plain := testServer(t, &fake{})
	if code, _ := plain("POST", "/reviews", "{}"); code != http.StatusNotFound {
		t.Errorf("normal instance /reviews: %d", code)
	}
}

func TestReviewProfileFromEnv(t *testing.T) {
	good := map[string]string{"CUBICLE_REVIEW_TOKEN": reviewToken, "CUBICLE_REVIEW_MANIFEST_SHA256": sha(policyJSON),
		"CUBICLE_BACKEND": "docker", "CUBICLE_DOCKER_IMAGE": "python:3.12-slim@sha256:" + sha("img")}
	env := func(over map[string]string) func(string) string {
		return func(k string) string {
			if v, ok := over[k]; ok {
				return v
			}
			return good[k]
		}
	}
	if p, err := reviewProfileFromEnv(env(nil), "127.0.0.1:8795", reviewKey); err != nil || p == nil || p.manifestSHA != sha(policyJSON) {
		t.Fatalf("good: %v", err)
	}
	if p, err := reviewProfileFromEnv(env(map[string]string{"CUBICLE_REVIEW_TOKEN": ""}), "0.0.0.0:80", "demo-key"); p != nil || err != nil {
		t.Fatalf("off: %v", err)
	}
	for name, c := range map[string]struct {
		over      map[string]string
		addr, key string
	}{
		"short token":    {map[string]string{"CUBICLE_REVIEW_TOKEN": "short"}, "127.0.0.1:1", reviewKey},
		"token is key":   {map[string]string{"CUBICLE_REVIEW_TOKEN": reviewToken}, "127.0.0.1:1", reviewToken},
		"demo key":       {nil, "127.0.0.1:1", "demo-key"},
		"short key":      {nil, "127.0.0.1:1", "k"},
		"no pin":         {map[string]string{"CUBICLE_REVIEW_MANIFEST_SHA256": ""}, "127.0.0.1:1", reviewKey},
		"kube backend":   {map[string]string{"CUBICLE_BACKEND": ""}, "127.0.0.1:1", reviewKey},
		"network":        {map[string]string{"CUBICLE_DOCKER_NETWORK": "cubicle-egress"}, "127.0.0.1:1", reviewKey},
		"egress":         {map[string]string{"CUBICLE_EGRESS_URL": "http://x"}, "127.0.0.1:1", reviewKey},
		"unpinned image": {map[string]string{"CUBICLE_DOCKER_IMAGE": "python:3.12-slim"}, "127.0.0.1:1", reviewKey},
		"public bind":    {nil, "0.0.0.0:8795", reviewKey},
		"all interfaces": {nil, ":8795", reviewKey},
		"lan address":    {nil, "192.168.1.5:8795", reviewKey},
		"hostname":       {nil, "example.com:8795", reviewKey},
	} {
		if p, err := reviewProfileFromEnv(env(c.over), c.addr, c.key); err == nil || p != nil {
			t.Errorf("%s: accepted", name)
		}
	}
	_ = fmt.Sprint
}
