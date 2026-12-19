// Package audit is Recorder v0: an append-only, hash-chained JSONL log per sandbox.
package audit

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/binding"
)

type Event struct {
	Seq         int       `json:"seq"`
	Time        time.Time `json:"time"`
	Sandbox     string    `json:"sandbox"`
	Type        string    `json:"type"`            // session_start | exec | file | network | revoke | acceptance | session_end
	Actor       string    `json:"actor,omitempty"` // "" = the agent; "cubicle" = the acceptance runner
	Command     string    `json:"command,omitempty"`
	ExitCode    *int      `json:"exit_code,omitempty"`
	DurationMs  int64     `json:"duration_ms,omitempty"`
	StdoutBytes int       `json:"stdout_bytes,omitempty"`
	StderrBytes int       `json:"stderr_bytes,omitempty"`
	Path        string    `json:"path,omitempty"`
	Change      string    `json:"change,omitempty"` // created | modified | deleted
	Size        int64     `json:"size,omitempty"`
	ExecSeq     int       `json:"exec_seq,omitempty"` // exec that caused a file change
	// network: one connection attempt through the egress proxy
	Host      string   `json:"host,omitempty"`
	Port      int      `json:"port,omitempty"`
	Method    string   `json:"method,omitempty"`
	Decision  string   `json:"decision,omitempty"` // allowed | learned | blocked
	Reason    string   `json:"reason,omitempty"`
	Status    int      `json:"status,omitempty"`
	BytesUp   int64    `json:"bytes_up,omitempty"`
	BytesDown int64    `json:"bytes_down,omitempty"`
	TLS       string   `json:"tls,omitempty"`
	Secrets   []string `json:"secrets,omitempty"`
	// revoke: DurationMs is the time to cut network and credentials; RevokeKillMs adds the pod kill
	RevokeKillMs int64 `json:"revoke_kill_ms,omitempty"`
	Closed       int   `json:"closed,omitempty"`
	// acceptance: the customer's manifest run against the final tree
	Name      string        `json:"name,omitempty"`
	Manifest  string        `json:"manifest,omitempty"` // sha256 of the manifest JSON
	Version   int           `json:"version,omitempty"`  // the manifest's own version
	Tree      string        `json:"tree,omitempty"`     // tree digest before the checks
	TreeAfter string        `json:"tree_after,omitempty"`
	Results   []CheckResult `json:"results,omitempty"`
	// Subject names the revision a review ran on. Nil for every unbound event, so older
	// events serialize, and hash, exactly as before.
	Subject *binding.Subject `json:"subject,omitempty"`
	// session_start: the egress policy the sandbox was given (Secrets: "NAME@host" grants)
	Mode  string   `json:"mode,omitempty"`
	Allow []string `json:"allow,omitempty"`
	Prev  string   `json:"prev"`
	Hash  string   `json:"hash"`
}

type CheckResult struct {
	Name     string `json:"name"`
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
}

func hashOf(e Event) string {
	e.Hash = ""
	b, _ := json.Marshal(e)
	h := sha256.Sum256(append([]byte(e.Prev), b...))
	return hex.EncodeToString(h[:])
}

type chain struct {
	seq  int
	prev string
}

type Recorder struct {
	Dir    string
	mu     sync.Mutex
	chains map[string]*chain
	gaps   map[string]int // sandbox -> events whose write failed, not yet noted in the log
	// Sink, if set, gets every batch after it is written locally, in order (e.g. to ship
	// it to S3). It must not block.
	Sink func(sandbox string, evs []Event, lines []byte)
	// open opens the log for appending; tests replace it to simulate a full disk.
	open func(path string) (logFile, error)
}

type logFile interface {
	io.Writer
	Stat() (os.FileInfo, error)
	Truncate(size int64) error
	Close() error
}

func NewRecorder(dir string) (*Recorder, error) {
	return &Recorder{Dir: dir, chains: map[string]*chain{}, gaps: map[string]int{}}, os.MkdirAll(dir, 0o755)
}

func (r *Recorder) Path(sandbox string) string { return filepath.Join(r.Dir, sandbox+".jsonl") }

// GapType is the event the recorder writes first after a failed write: Count events
// (Size) are missing from the log, so no receipt built from it is complete.
const GapType = "audit_gap"

// Record appends events for one sandbox atomically and returns them with seq and hashes set.
// If the write fails, the log is left as it was (a partial line is cut off), the chain
// doesn't advance, and the next successful Record starts with an audit_gap event.
func (r *Recorder) Record(sandbox string, evs ...Event) ([]Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.chains[sandbox]
	if c == nil {
		// First write since this process started (or since a failed write): continue the
		// chain the log on disk actually has. A log that doesn't verify is never extended.
		c = &chain{}
		old, err := Read(r.Path(sandbox))
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("audit log %s: %w (not appending)", sandbox, err)
		}
		if n := len(old); n > 0 {
			c.seq, c.prev = old[n-1].Seq, old[n-1].Hash
		}
		r.chains[sandbox] = c
	}
	out := append([]Event(nil), evs...)
	if n := r.gaps[sandbox]; n > 0 {
		out = append([]Event{{Type: GapType, Size: int64(n), Reason: "events could not be written to the audit log"}}, out...)
	}
	seq, prev := c.seq, c.prev
	var batch bytes.Buffer
	for i := range out {
		seq++
		out[i].Seq, out[i].Sandbox, out[i].Prev = seq, sandbox, prev
		if out[i].Time.IsZero() {
			out[i].Time = time.Now().UTC()
		}
		out[i].Hash = hashOf(out[i])
		prev = out[i].Hash
		b, _ := json.Marshal(out[i])
		batch.Write(append(b, '\n'))
	}
	if err := r.append(sandbox, batch.Bytes()); err != nil {
		r.gaps[sandbox] += len(evs)
		delete(r.chains, sandbox) // re-read the log on the next write
		return nil, fmt.Errorf("audit log %s: %w", sandbox, err)
	}
	c.seq, c.prev = seq, prev
	delete(r.gaps, sandbox)
	if r.Sink != nil && len(out) > 0 {
		r.Sink(sandbox, out, batch.Bytes())
	}
	if len(out) > len(evs) {
		out = out[1:] // the caller gets back the events it passed
	}
	return out, nil
}

// ReadPending reads the sandbox's log together with the number of events whose write failed
// and that the log does not note yet (the audit_gap the next successful Record writes). Both
// come from one moment, under the write lock, so a gap is counted once: either pending or in
// the log. Pending counts live in memory only and do not survive a restart.
func (r *Recorder) ReadPending(sandbox string) ([]Event, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	evs, err := Read(r.Path(sandbox))
	return evs, r.gaps[sandbox], err
}

// append writes b at the end of the log, or leaves the log exactly as it was.
func (r *Recorder) append(sandbox string, b []byte) error {
	open := r.open
	if open == nil {
		open = func(p string) (logFile, error) { return os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644) }
	}
	f, err := open(r.Path(sandbox))
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		if terr := f.Truncate(st.Size()); terr != nil {
			return fmt.Errorf("%w; cutting the partial write also failed: %v", err, terr)
		}
		return err
	}
	return nil
}

// Read loads a log and verifies the hash chain and sequence.
func Read(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var evs []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	prev := ""
	for sc.Scan() {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return evs, fmt.Errorf("line %d: %w", len(evs)+1, err)
		}
		if e.Prev != prev || e.Hash != hashOf(e) || e.Seq != len(evs)+1 {
			return evs, fmt.Errorf("chain broken at seq %d", e.Seq)
		}
		prev = e.Hash
		evs = append(evs, e)
	}
	return evs, sc.Err()
}
