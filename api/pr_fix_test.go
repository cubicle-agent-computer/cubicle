package main

// Coverage for the PR #41 review fixes beyond the reproductions in pr_review_test.go:
// recovery, repeated reads, and the cases that must keep working.

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

func count(evs []audit.Event, typ string) int {
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func withKeys(t *testing.T, s *Server) {
	t.Helper()
	dir := t.TempDir()
	var err error
	if s.signer.EC, err = receipt.LoadOrCreateKey(filepath.Join(dir, "k.pem")); err != nil {
		t.Fatal(err)
	}
	if s.signer.PQ, err = receipt.LoadOrCreatePQKey(filepath.Join(dir, "k-mldsa.pem")); err != nil {
		t.Fatal(err)
	}
}

// #41: a lost write shows in every receipt, signed ones included, before the next append
// writes the gap; afterwards it is in the log once and the chain still verifies.
func TestPRPendingGapRecovery(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the read-only log")
	}
	f := &fake{}
	s, do := testServer(t, f)
	withKeys(t, s)
	id := create(t, do)
	path := "/sandboxes/" + id + "/exec"
	if c, _ := do("POST", path, `{"cmd":"pytest"}`); c != 200 {
		t.Fatal(c)
	}
	if r := receiptOf(t, do, id); r.Verdict != receipt.Verified {
		t.Fatalf("passing session: %s %v", r.Verdict, r.Reasons)
	}
	f.set(func(f *fake) { f.execCode = 1 })
	os.Chmod(s.rec.Path(id), 0o444)
	c, _ := do("POST", path, `{"cmd":"pytest"}`)
	os.Chmod(s.rec.Path(id), 0o644)
	if c != 500 {
		t.Fatal(c)
	}
	before := events(t, s, id)
	code, body := do("GET", "/sandboxes/"+id+"/receipt?format=signed", "")
	if code != 200 {
		t.Fatal(code, body)
	}
	var env receipt.Envelope
	json.Unmarshal([]byte(body), &env)
	r, err := receipt.Verify(env, s.signer.Public())
	if err != nil || r.Verdict == receipt.Verified || len(r.Incomplete) != 1 || !strings.Contains(r.Incomplete[0], "1 event(s) could not be written") {
		t.Fatalf("signed receipt with a pending gap: %v %s %v", err, r.Verdict, r.Incomplete)
	}
	if r.Events != len(before) || len(events(t, s, id)) != len(before) {
		t.Fatalf("reading a receipt changed the log or its count: %d, %d", r.Events, len(before))
	}
	// The next append writes the gap; it is counted once from then on.
	f.set(func(f *fake) { f.execCode = 0 })
	if c, _ := do("POST", path, `{"cmd":"pytest"}`); c != 200 {
		t.Fatal(c)
	}
	evs := events(t, s, id) // verifies the chain
	if count(evs, audit.GapType) != 1 || evs[len(before)].Type != audit.GapType || evs[len(before)].Size != 1 {
		t.Fatalf("gap not written once, in place: %+v", evs[len(before):])
	}
	if r := receiptOf(t, do, id); r.Verdict == receipt.Verified || len(r.Incomplete) != 1 {
		t.Fatalf("after the gap is written: %s %v", r.Verdict, r.Incomplete)
	}
}

// #41: a failed snapshot after a command or a file write is in the record; the last good
// snapshot still finds the change later, and the record stays incomplete.
func TestPRSnapshotGapRecorded(t *testing.T) {
	for _, step := range []struct{ method, path, body string }{
		{"POST", "/exec", `{"cmd":"pytest"}`},
		{"PUT", "/files?path=/workspace/a.py", "x"},
	} {
		f := &fake{files: map[string]FileInfo{"/workspace/a.py": {Size: 1, MTime: 1}}}
		s, do := testServer(t, f)
		id := create(t, do)
		do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`)
		if r := receiptOf(t, do, id); r.Verdict != receipt.Verified {
			t.Fatalf("passing session: %s %v", r.Verdict, r.Reasons)
		}
		f.set(func(f *fake) { f.snapErr = errors.New("snapshot unavailable") })
		if c, _ := do(step.method, "/sandboxes/"+id+step.path, step.body); c >= 300 {
			t.Fatalf("%s: %d", step.path, c)
		}
		if n := count(events(t, s, id), "incomplete"); n != 1 {
			t.Fatalf("%s: %d incomplete events", step.path, n)
		}
		f.set(func(f *fake) { f.snapErr = nil; f.files["/workspace/a.py"] = FileInfo{Size: 2, MTime: 2} })
		do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`)
		evs := events(t, s, id)
		if count(evs, "file") != 1 || count(evs, "incomplete") != 1 {
			t.Fatalf("%s: after recovery %+v", step.path, evs)
		}
		if r := receiptOf(t, do, id); r.Verdict == receipt.Verified || len(r.Incomplete) != 1 {
			t.Fatalf("%s: %s %v", step.path, r.Verdict, r.Incomplete)
		}
	}
}

// The plain pipeline treeDigest replaced: the same digest whenever every stage works.
const oldTreeDigest = `cd "$1" && find . -type f ! -path '*/__pycache__/*' ! -name '*.pyc' ! -path '*/.pytest_cache/*' -print0 | LC_ALL=C sort -z | xargs -0 -r sha256sum | sha256sum | cut -d' ' -f1`

func runDigest(t *testing.T, script, dir string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	cmd := exec.Command("sh", "-c", script, "_", dir)
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	return strings.TrimSpace(out.String()), errb.String(), err
}

// #41: an empty tree is a measurement; a listing, sort or read that fails is not.
func TestPRTreeDigestStages(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "sub", "__pycache__"), 0o755)
	os.WriteFile(filepath.Join(d, "a.py"), []byte("a"), 0o600)
	os.WriteFile(filepath.Join(d, "sub", "b c.txt"), []byte("b"), 0o600)
	os.WriteFile(filepath.Join(d, "sub", "__pycache__", "x.pyc"), []byte("x"), 0o600)
	got, _, err := runDigest(t, treeDigest, d)
	want, _, _ := runDigest(t, oldTreeDigest, d)
	if err != nil || got != want || !hex64RE.MatchString(got) {
		t.Fatalf("normal tree: %q %v, want %q", got, err, want)
	}
	const emptySHA = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if got, _, err := runDigest(t, treeDigest, t.TempDir()); err != nil || got != emptySHA {
		t.Fatalf("empty tree: %q %v", got, err)
	}
	if _, _, err := runDigest(t, treeDigest, filepath.Join(d, "missing")); err == nil {
		t.Fatal("missing work dir measured")
	}
	if os.Geteuid() != 0 {
		os.Chmod(filepath.Join(d, "a.py"), 0)
		got, stderr, err := runDigest(t, treeDigest, d)
		os.Chmod(filepath.Join(d, "a.py"), 0o600)
		if err == nil || got != "" || !strings.Contains(stderr, "reading files failed") {
			t.Fatalf("unreadable file: %q %v %q", got, err, stderr)
		}
	}
	for _, tool := range []string{"find", "sort"} {
		t.Run(tool, func(t *testing.T) {
			tools := t.TempDir()
			os.WriteFile(filepath.Join(tools, tool), []byte("#!/bin/sh\nexit 1\n"), 0o700)
			t.Setenv("PATH", tools+":"+os.Getenv("PATH"))
			if got, _, err := runDigest(t, treeDigest, d); err == nil || got != "" {
				t.Fatalf("%s failed, digest %q %v", tool, got, err)
			}
		})
	}
}
