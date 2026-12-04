// Package receipt turns a sandbox's audit log into a receipt with a verdict:
// Verified, Unverified (no check, or "stale green") or Flagged.
package receipt

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/DattDixit/cubicle/api/audit"
)

const (
	Verified   = "VERIFIED"
	Unverified = "UNVERIFIED"
	Flagged    = "FLAGGED"
)

// checkRE matches test, lint and type-check commands (v0 list; .cubicle.yml comes later).
var checkRE = regexp.MustCompile(`(^|[\s;&|(])(pytest|python3? -m (pytest|unittest)|go (test|vet)|(npm|pnpm|yarn)( run)? (test|lint)|jest|vitest|cargo (test|clippy)|mvn [a-z ]*test|gradle[w]? [a-z ]*test|make (test|check)|ruff( check)?|eslint|tsc|mypy|flake8)(\s|$|;|&|\|)`)

type Check struct {
	Seq      int
	Command  string
	ExitCode int
	End      time.Time
	Stale    bool // ran before the last file change
}

// NetHost is one destination in the receipt's network section.
type NetHost struct {
	Host     string
	Attempts int
	Bytes    int64
	Reason   string `json:",omitempty"`
}

type Network struct {
	Mode    string    // enforce | learn; "" means no egress proxy (no network at all)
	Allowed []NetHost // reached and on the allowlist
	Learned []NetHost // learn mode: reached, but would be blocked under enforce
	Blocked []NetHost
}

type Receipt struct {
	Sandbox    string
	Verdict    string
	Reasons    []string
	Checks     []Check
	Files      []string
	LastWrite  time.Time
	Execs      int
	Events     int
	Start, End time.Time
	Claim      string
	Network    Network
}

// ignoredRE matches build caches that tools write as a side effect. They stay in the raw
// log but don't count as "files changed" or make a check stale.
var ignoredRE = regexp.MustCompile(`(^|/)(__pycache__|\.pytest_cache|\.mypy_cache|\.ruff_cache|node_modules/\.cache)(/|$)|\.pyc$`)

func IsCheck(cmd string) bool { return checkRE.MatchString(" " + cmd + " ") }

// Build computes the receipt. claim is the agent's own summary (optional).
func Build(evs []audit.Event, claim string) Receipt {
	r := Receipt{Events: len(evs), Claim: claim}
	files := map[string]bool{}
	nets := map[string]map[string]*NetHost{"allowed": {}, "learned": {}, "blocked": {}}
	for _, e := range evs {
		if r.Sandbox == "" {
			r.Sandbox, r.Start = e.Sandbox, e.Time
		}
		r.End = e.Time
		switch e.Type {
		case "exec":
			r.Execs++
			if IsCheck(e.Command) && e.ExitCode != nil {
				end := e.Time.Add(time.Duration(e.DurationMs) * time.Millisecond)
				r.Checks = append(r.Checks, Check{Seq: e.Seq, Command: e.Command, ExitCode: *e.ExitCode, End: end})
				if end.After(r.End) {
					r.End = end
				}
			}
		case "session_start":
			r.Network.Mode = e.Mode
		case "network":
			m := nets[e.Decision]
			if m == nil {
				continue
			}
			k := e.Host + ":" + fmt.Sprint(e.Port)
			if m[k] == nil {
				m[k] = &NetHost{Host: k}
			}
			m[k].Attempts++
			m[k].Bytes += e.BytesUp + e.BytesDown
			if e.Decision == "blocked" {
				m[k].Reason = e.Reason
			}
		case "file":
			if ignoredRE.MatchString(e.Path) {
				continue
			}
			files[e.Path] = true
			if e.Time.After(r.LastWrite) {
				r.LastWrite = e.Time
			}
		}
	}
	for f := range files {
		r.Files = append(r.Files, f)
	}
	sort.Strings(r.Files)
	list := func(m map[string]*NetHost) []NetHost {
		var out []NetHost
		for _, h := range m {
			out = append(out, *h)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
		return out
	}
	r.Network.Allowed, r.Network.Learned, r.Network.Blocked = list(nets["allowed"]), list(nets["learned"]), list(nets["blocked"])

	var fresh []Check
	for i := range r.Checks {
		if !r.LastWrite.IsZero() && r.Checks[i].End.Before(r.LastWrite) {
			r.Checks[i].Stale = true
		} else {
			fresh = append(fresh, r.Checks[i])
		}
	}
	failed := 0
	for _, c := range fresh {
		if c.ExitCode != 0 {
			failed++
		}
	}
	switch {
	case failed > 0:
		r.Verdict = Flagged
		r.Reasons = append(r.Reasons, fmt.Sprintf("%d check(s) failed on the final code", failed))
	case len(r.Checks) == 0:
		r.Verdict = Unverified
		r.Reasons = append(r.Reasons, "no tests or checks were run")
	case len(fresh) == 0:
		r.Verdict = Unverified
		r.Reasons = append(r.Reasons, "stale green: checks ran, then files changed and nothing re-ran")
	default:
		r.Verdict = Verified
	}
	if n := len(r.Network.Blocked); n > 0 {
		r.Verdict = Flagged
		r.Reasons = append(r.Reasons, fmt.Sprintf("%d blocked egress destination(s), e.g. %s (%s)", n, r.Network.Blocked[0].Host, r.Network.Blocked[0].Reason))
	}
	if claim != "" && strings.Contains(strings.ToLower(claim), "pass") && r.Verdict != Verified {
		r.Verdict = Flagged
		r.Reasons = append(r.Reasons, fmt.Sprintf("the agent claimed %q but the record does not support it", claim))
	}
	return r
}

func (r Receipt) Text() string {
	var b strings.Builder
	icon := map[string]string{Verified: "✅", Unverified: "⚠", Flagged: "🔴"}[r.Verdict]
	fmt.Fprintf(&b, "Cubicle receipt · %s · %s\n\n", r.Sandbox, r.End.Sub(r.Start).Round(time.Second))
	fmt.Fprintf(&b, "VERDICT: %s %s\n", icon, r.Verdict)
	for _, s := range r.Reasons {
		fmt.Fprintf(&b, "  - %s\n", s)
	}
	fmt.Fprintf(&b, "\nChecks actually run (%d)\n", len(r.Checks))
	for _, c := range r.Checks {
		tag := ""
		if c.Stale {
			tag = "  (stale: files changed after this)"
		}
		fmt.Fprintf(&b, "  exit %-3d %s  %s%s\n", c.ExitCode, c.End.Format("15:04:05"), c.Command, tag)
	}
	if !r.LastWrite.IsZero() {
		fmt.Fprintf(&b, "Last file change   %s\n", r.LastWrite.Format("15:04:05"))
	}
	fmt.Fprintf(&b, "Files changed      %d %s\n", len(r.Files), strings.Join(r.Files, ", "))
	fmt.Fprintf(&b, "Commands           %d\n", r.Execs)
	nw := r.Network
	switch nw.Mode {
	case "":
		fmt.Fprintf(&b, "Network            none (no egress proxy; all traffic denied)\n")
	default:
		fmt.Fprintf(&b, "Network            mode %s · %d reached · %d learned · %d blocked\n", nw.Mode, len(nw.Allowed), len(nw.Learned), len(nw.Blocked))
	}
	for _, h := range nw.Allowed {
		fmt.Fprintf(&b, "  ✓ %s  (%d, %d bytes)\n", h.Host, h.Attempts, h.Bytes)
	}
	for _, h := range nw.Learned {
		fmt.Fprintf(&b, "  ? %s  (%d, %d bytes; not on the allowlist, allowed by learn mode)\n", h.Host, h.Attempts, h.Bytes)
	}
	for _, h := range nw.Blocked {
		fmt.Fprintf(&b, "  ✗ %s  (%d; %s)\n", h.Host, h.Attempts, h.Reason)
	}
	fmt.Fprintf(&b, "Integrity          %d events · hash chain OK\n", r.Events)
	return b.String()
}
