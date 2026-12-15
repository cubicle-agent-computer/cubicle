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
	// Sink, if set, gets every batch after it is written locally, in order (e.g. to ship
	// it to S3). It must not block.
	Sink func(sandbox string, evs []Event, lines []byte)
}

func NewRecorder(dir string) (*Recorder, error) {
	return &Recorder{Dir: dir, chains: map[string]*chain{}}, os.MkdirAll(dir, 0o755)
}

func (r *Recorder) Path(sandbox string) string { return filepath.Join(r.Dir, sandbox+".jsonl") }

// Record appends events for one sandbox atomically and returns them with seq and hashes set.
func (r *Recorder) Record(sandbox string, evs ...Event) ([]Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.chains[sandbox]
	if c == nil {
		// First write since this process started: continue an existing log's chain (the
		// API may have restarted mid-session). A log that doesn't verify is never extended.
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
	f, err := os.OpenFile(r.Path(sandbox), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var batch bytes.Buffer
	w := bufio.NewWriter(io.MultiWriter(f, &batch))
	for i := range evs {
		c.seq++
		evs[i].Seq, evs[i].Sandbox, evs[i].Prev = c.seq, sandbox, c.prev
		if evs[i].Time.IsZero() {
			evs[i].Time = time.Now().UTC()
		}
		evs[i].Hash = hashOf(evs[i])
		c.prev = evs[i].Hash
		b, _ := json.Marshal(evs[i])
		w.Write(append(b, '\n'))
	}
	if err := w.Flush(); err != nil {
		return evs, err
	}
	if r.Sink != nil && len(evs) > 0 {
		r.Sink(sandbox, evs, batch.Bytes())
	}
	return evs, nil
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
