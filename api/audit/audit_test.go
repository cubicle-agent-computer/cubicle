package audit

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/binding"
)

func TestChainAndTamper(t *testing.T) {
	r, _ := NewRecorder(t.TempDir())
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ { // parallel writers: no event lost, chain stays valid
		wg.Add(1)
		go func() { defer wg.Done(); r.Record("s", Event{Type: "exec", Command: "true"}) }()
	}
	wg.Wait()
	evs, err := Read(r.Path("s"))
	if err != nil || len(evs) != 50 {
		t.Fatalf("got %d events, err %v; want 50, nil", len(evs), err)
	}
	b, _ := os.ReadFile(r.Path("s"))
	os.WriteFile(r.Path("s"), []byte(strings.Replace(string(b), `"command":"true"`, `"command":"rm -rf /"`, 1)), 0o644)
	if _, err := Read(r.Path("s")); err == nil {
		t.Fatal("edited log should fail the chain check")
	}
}

func TestResumeAfterRestart(t *testing.T) {
	dir := t.TempDir()
	r1, _ := NewRecorder(dir)
	r1.Record("s", Event{Type: "session_start"}, Event{Type: "exec", Command: "a"})
	r2, _ := NewRecorder(dir) // a new process
	if _, err := r2.Record("s", Event{Type: "exec", Command: "b"}); err != nil {
		t.Fatal(err)
	}
	evs, err := Read(r2.Path("s"))
	if err != nil || len(evs) != 3 || evs[2].Seq != 3 {
		t.Fatalf("chain after restart: %v, %d events", err, len(evs))
	}
	// A tampered log is never extended.
	b, _ := os.ReadFile(r2.Path("s"))
	os.WriteFile(r2.Path("s"), []byte(strings.Replace(string(b), `"command":"a"`, `"command":"x"`, 1)), 0o644)
	r3, _ := NewRecorder(dir)
	if _, err := r3.Record("s", Event{Type: "exec"}); err == nil {
		t.Fatal("appended to a broken log")
	}
}

// Logs written before the subject field existed keep their hashes: Read recomputes every
// hash with the current Event type. legacy-acceptance.jsonl was written by the v0.22.0
// recorder and includes an acceptance event.
func TestHistoricalLogsKeepTheirHashes(t *testing.T) {
	for _, n := range []string{"verified", "stale-green", "legacy-acceptance"} {
		evs, err := Read("../../testdata/receipts/" + n + ".jsonl")
		if err != nil || len(evs) == 0 {
			t.Fatalf("%s: %v", n, err)
		}
		for _, e := range evs {
			if e.Subject != nil {
				t.Fatalf("%s: seq %d has a subject", n, e.Seq)
			}
		}
		// Re-serializing an event gives the same bytes as the file, so the field is absent.
		b, _ := os.ReadFile("../../testdata/receipts/" + n + ".jsonl")
		line := strings.SplitN(string(b), "\n", 2)[0]
		out, _ := json.Marshal(evs[0])
		if string(out) != line {
			t.Fatalf("%s: re-serialized first event differs:\n%s\n%s", n, out, line)
		}
	}
}

func TestSubjectSurvivesReload(t *testing.T) {
	dir := t.TempDir()
	sj := &binding.Subject{Format: binding.Format, RepoID: "12345678", PR: 42, Head: strings.Repeat("1", 40),
		GitTree: strings.Repeat("2", 40), FilesSHA256: strings.Repeat("f", 64), ReviewID: strings.Repeat("ab", 16)}
	r1, _ := NewRecorder(dir)
	r1.Record("s", Event{Type: "session_start"}, Event{Type: "acceptance", Manifest: "m", Subject: sj})
	r2, _ := NewRecorder(dir) // a new process continues the chain
	if _, err := r2.Record("s", Event{Type: "session_end"}); err != nil {
		t.Fatal(err)
	}
	evs, err := Read(r2.Path("s"))
	if err != nil || len(evs) != 3 || evs[1].Subject == nil || *evs[1].Subject != *sj {
		t.Fatalf("after reload: %v %+v", err, evs)
	}
	if evs[0].Subject != nil || evs[2].Subject != nil {
		t.Fatal("subject leaked to other events")
	}
	// The subject is inside the hash: changing the PR breaks the chain.
	b, _ := os.ReadFile(r2.Path("s"))
	os.WriteFile(r2.Path("s"), []byte(strings.Replace(string(b), `"pr":42`, `"pr":43`, 1)), 0o644)
	if _, err := Read(r2.Path("s")); err == nil {
		t.Fatal("edited subject kept the chain")
	}
}

// flaky writes only `room` bytes of each write while full is set, then fails, like a disk
// that fills up mid-line.
type flaky struct {
	*os.File
	full    *bool
	noTrunc bool
	room    int
}

func (f flaky) Write(b []byte) (int, error) {
	if *f.full {
		n, _ := f.File.Write(b[:f.room])
		return n, errors.New("no space left on device")
	}
	return f.File.Write(b)
}

func (f flaky) Truncate(n int64) error {
	if f.noTrunc {
		return errors.New("read-only file system")
	}
	return f.File.Truncate(n)
}

func flakyRecorder(t *testing.T, full *bool, noTrunc bool) *Recorder {
	r, _ := NewRecorder(t.TempDir())
	r.open = func(p string) (logFile, error) {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		return flaky{File: f, full: full, noTrunc: noTrunc, room: 20}, err
	}
	return r
}

func TestFailedWriteLeavesChainIntact(t *testing.T) {
	full := false
	r := flakyRecorder(t, &full, false)
	if _, err := r.Record("s", Event{Type: "exec", Command: "one"}); err != nil {
		t.Fatal(err)
	}
	full = true
	if _, err := r.Record("s", Event{Type: "exec", Command: "two"}, Event{Type: "file", Path: "x"}); err == nil {
		t.Fatal("a failed write reported success")
	}
	full = false
	got, err := r.Record("s", Event{Type: "exec", Command: "three"})
	if err != nil || len(got) != 1 || got[0].Command != "three" || got[0].Seq != 3 {
		t.Fatalf("after recovery: %v %+v", err, got)
	}
	evs, err := Read(r.Path("s"))
	if err != nil || len(evs) != 3 {
		t.Fatalf("log after a failed write: %v, %d events", err, len(evs))
	}
	if g := evs[1]; g.Type != GapType || g.Size != 2 || g.Seq != 2 {
		t.Fatalf("want a gap note for 2 lost events at seq 2, got %+v", g)
	}
	// The gap is noted once.
	r.Record("s", Event{Type: "exec", Command: "four"})
	evs, _ = Read(r.Path("s"))
	if len(evs) != 4 || evs[3].Type != "exec" {
		t.Fatalf("gap noted twice: %+v", evs[3])
	}
}

// If the partial line can't be removed, the log no longer verifies and is never extended.
func TestUnrepairableWriteStopsTheLog(t *testing.T) {
	full := false
	r := flakyRecorder(t, &full, true)
	r.Record("s", Event{Type: "exec", Command: "one"})
	full = true
	if _, err := r.Record("s", Event{Type: "exec", Command: "two"}); err == nil || !strings.Contains(err.Error(), "partial write") {
		t.Fatalf("want the truncate failure reported, got %v", err)
	}
	full = false
	if _, err := r.Record("s", Event{Type: "exec", Command: "three"}); err == nil {
		t.Fatal("appended after a partial line")
	}
}
