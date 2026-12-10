// Package export makes a redacted diagnostic export of a session: allowlisted metadata
// only, so a customer can send it to Cubicle support without sending code, commands,
// paths, hosts or output. Free text is never copied; identifiers are keyed hashes, so the
// customer (who holds the key) can match them back and we can't.
package export

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

const Format = "cubicle.export/v1"

type Event struct {
	Seq        int       `json:"seq"`
	Time       time.Time `json:"time"`
	Type       string    `json:"type"`
	Actor      string    `json:"actor,omitempty"`
	Program    string    `json:"program,omitempty"` // first word of the command, only if on the known list
	IsCheck    bool      `json:"is_check,omitempty"`
	ExitCode   *int      `json:"exit_code,omitempty"`
	DurationMs int64     `json:"duration_ms,omitempty"`
	OutBytes   int       `json:"out_bytes,omitempty"`
	Change     string    `json:"change,omitempty"`
	Ext        string    `json:"ext,omitempty"`  // file extension only
	Ref        string    `json:"ref,omitempty"`  // keyed hash of the path or host
	Port       int       `json:"port,omitempty"` // network
	Decision   string    `json:"decision,omitempty"`
	Secrets    int       `json:"secrets,omitempty"` // how many were injected, never which
}

type Export struct {
	Format    string         `json:"format"`
	Verdict   string         `json:"verdict"`
	Reasons   []string       `json:"reasons"` // categories, not the receipt's free text
	Events    []Event        `json:"events"`
	Counts    map[string]int `json:"counts"`
	ChainHead string         `json:"chain_head"` // hash of the last log event, ties this export to the log
}

// programs that are safe to name. Anything else becomes "other".
var programs = map[string]bool{"python": true, "python3": true, "pip": true, "pip3": true, "pytest": true, "go": true,
	"npm": true, "pnpm": true, "yarn": true, "node": true, "cargo": true, "make": true, "git": true, "sed": true, "cat": true,
	"ls": true, "cd": true, "mkdir": true, "rm": true, "cp": true, "mv": true, "echo": true, "sh": true, "bash": true,
	"ruff": true, "eslint": true, "tsc": true, "mypy": true, "jest": true, "vitest": true, "mvn": true, "gradle": true, "touch": true}

func program(cmd string) string {
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return ""
	}
	p := path.Base(f[0])
	if programs[p] {
		return p
	}
	return "other"
}

var categories = []struct{ match, cat string }{
	{"stale green", "stale_green"}, {"the agent claimed", "claim_contradicted"}, {"blocked egress", "egress_blocked"},
	{"agent or CI configuration", "config_edit"}, {"acceptance failed", "acceptance_failed"}, {"changed the tree", "acceptance_tree_changed"},
	{"after acceptance", "edited_after_acceptance"}, {"failed on the final code", "check_failed"}, {"no tests", "no_checks"},
	{"no checks", "acceptance_empty"},
}

func category(reason string) string {
	for _, c := range categories {
		if strings.Contains(reason, c.match) {
			return c.cat
		}
	}
	return "other"
}

// Redact builds the export. key is the customer's secret for the keyed hashes.
func Redact(evs []audit.Event, key []byte) Export {
	ref := func(s string) string {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(s))
		return hex.EncodeToString(m.Sum(nil))[:16]
	}
	r := receipt.Build(evs, "")
	x := Export{Format: Format, Verdict: r.Verdict, Counts: map[string]int{}, Reasons: []string{}}
	for _, why := range r.Reasons {
		x.Reasons = append(x.Reasons, category(why))
	}
	for _, e := range evs {
		o := Event{Seq: e.Seq, Time: e.Time, Type: e.Type, Actor: e.Actor}
		switch e.Type {
		case "exec":
			o.Program, o.IsCheck, o.ExitCode, o.DurationMs, o.OutBytes = program(e.Command), receipt.IsCheck(e.Command), e.ExitCode, e.DurationMs, e.StdoutBytes+e.StderrBytes
		case "file":
			o.Change, o.Ext, o.Ref = e.Change, path.Ext(e.Path), ref(e.Path)
		case "network":
			o.Port, o.Decision, o.Ref, o.Secrets, o.DurationMs = e.Port, e.Decision, ref(e.Host), len(e.Secrets), e.DurationMs
		case "revoke":
			o.DurationMs = e.DurationMs
		case "acceptance":
			for _, c := range e.Results {
				if c.ExitCode != 0 {
					x.Counts["acceptance_failures"]++
				}
			}
		}
		x.Counts[e.Type]++
		x.Events = append(x.Events, o)
		x.ChainHead = e.Hash
	}
	return x
}
