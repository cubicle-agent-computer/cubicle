// Package receipt turns a sandbox's audit log into a receipt with a verdict:
// Verified, Unverified (no check, or "stale green") or Flagged.
package receipt

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/binding"
)

const (
	Verified   = "VERIFIED"
	Unverified = "UNVERIFIED"
	Flagged    = "FLAGGED"
)

// checkRE matches test, lint and type-check commands (v0 list; .cubicle.yml comes later).
var checkRE = regexp.MustCompile(`(^|[\s;&|(])(pytest|python3?(\.\d+)?(\s+-[A-Za-z]+(\s+[^-\s]\S*)?)*\s+-m\s+(pytest|unittest)|go (test|vet)|(npm|pnpm|yarn)( run)? (test|lint)|jest|vitest|cargo (test|clippy)|mvn [a-z ]*test|gradle[w]? [a-z ]*test|make (test|check)|ruff( check)?|eslint|tsc|mypy|flake8)(\s|$|;|&|\|)`)

type Check struct {
	Seq      int
	Command  string
	ExitCode int
	End      time.Time
	Stale    bool // ran before the last file change
	Masked   bool // piped into another command, so its exit code isn't the check's
}

// NetHost is one destination in the receipt's network section.
type NetHost struct {
	Host     string
	Attempts int
	Bytes    int64
	Reason   string `json:",omitempty"`
}

type Network struct {
	Mode string   // enforce | learn; "" means no egress proxy (no network at all)
	KX   []string // TLS key exchanges seen, e.g. "client X25519MLKEM768" (intercepted) or "server X25519" (tunnel)
	// Classical: destinations whose TLS had no post-quantum hybrid key exchange (TLS 1.2,
	// or TLS 1.3 with a classical group). Listed, not a verdict change (PLAN §4.6 item 2).
	Classical []string
	Allowed   []NetHost // reached and on the allowlist
	Learned   []NetHost // learn mode: reached, but would be blocked under enforce
	Blocked   []NetHost
}

type Receipt struct {
	Sandbox     string
	Verdict     string
	Reasons     []string
	Checks      []Check
	Files       []string
	LastWrite   time.Time
	Execs       int
	Events      int
	Start, End  time.Time
	Claim       string
	Network     Network
	Secrets     []SecretUse
	Revoke      *Revoke     `json:",omitempty"`
	ConfigEdits []string    // agent or CI configuration the agent changed
	Acceptance  *Acceptance `json:",omitempty"`
	ReplayURL   string      `json:",omitempty"`
	Incomplete  []string    `json:",omitempty"` // evidence the record is missing; never VERIFIED
}

// Acceptance is the customer's manifest, run by Cubicle (not the agent) on the final tree.
type Acceptance struct {
	At        time.Time
	Manifest  string // sha256 of the manifest
	Version   int
	Tree      string // digest of the work dir the checks ran against
	TreeAfter string
	Results   []audit.CheckResult
	Stale     bool             // files changed after acceptance ran
	Subject   *binding.Subject `json:",omitempty"` // the revision this run is bound to; nil = unbound
}

// SecretUse is one granted secret. The agent only ever held the placeholder.
type SecretUse struct {
	Grant string // NAME@host
	Uses  int    // requests the proxy injected it into
}

type Revoke struct {
	At        time.Time
	NetworkMs int64 // network and credentials cut
	KillMs    int64 // pod force-deleted
	Closed    int   // live connections cut
	// KillUnconfirmed: the network was cut but the pod's kill failed (revoke must be retried).
	KillUnconfirmed bool `json:",omitempty"`
}

// ignoredRE matches build caches that tools write as a side effect. They stay in the raw
// log but don't count as "files changed" or make a check stale.
// configRE matches files that steer agents or CI. An agent changing these can widen its
// own permissions or persist instructions, so the receipt flags it (containment evidence).
var configRE = regexp.MustCompile(`(^|/)(\.claude|\.cursor|\.codex|\.gemini|\.github/workflows)/|(^|/)(CLAUDE\.md|AGENTS\.md|GEMINI\.md|\.mcp\.json|\.cursorrules|\.clinerules)$`)

var ignoredRE = regexp.MustCompile(`(^|/)(__pycache__|\.pytest_cache|\.mypy_cache|\.ruff_cache|node_modules/\.cache)(/|$)|\.pyc$`)

// installRE matches package installs ("pip install pytest" installs a check, it doesn't run one).
var installRE = regexp.MustCompile(`^(sudo\s+)?((python3?\s+-m\s+)?pip3?|uv\s+pip|uv|poetry|npm|pnpm|yarn|bun|cargo|go|apt(-get)?|brew|gem)\s+(install|add|i|get)\b`)

// segments splits a shell command on ; && || and returns the pipelines, each split on |.
func segments(cmd string) [][]string {
	var out [][]string
	for _, part := range regexp.MustCompile(`&&|\|\||;|\n`).Split(cmd, -1) {
		var pipe []string
		for _, p := range strings.Split(part, "|") {
			if p = strings.TrimSpace(p); p != "" {
				pipe = append(pipe, p)
			}
		}
		if len(pipe) > 0 {
			out = append(out, pipe)
		}
	}
	return out
}

func isCheckSeg(s string) bool {
	return !installRE.MatchString(strings.TrimSpace(s)) && checkRE.MatchString(" "+s+" ")
}

// IsCheck reports whether cmd runs a test, lint or type check (not just installs one).
func IsCheck(cmd string) bool {
	for _, pipe := range segments(cmd) {
		for _, s := range pipe {
			if isCheckSeg(s) {
				return true
			}
		}
	}
	return false
}

// masked reports whether every check in cmd is piped into something else (pytest | tail),
// so the exit code the shell returns is the last command's, not the check's.
func masked(cmd string) bool {
	found := false
	for _, pipe := range segments(cmd) {
		for i, s := range pipe {
			if isCheckSeg(s) {
				if i == len(pipe)-1 {
					return false
				}
				found = true
			}
		}
	}
	return found
}

// Build computes the receipt. claim is the agent's own summary (optional).
func Build(evs []audit.Event, claim string) Receipt {
	r := Receipt{Events: len(evs), Claim: claim}
	files := map[string]bool{}
	nets := map[string]map[string]*NetHost{"allowed": {}, "learned": {}, "blocked": {}}
	uses, kx, classical := map[string]int{}, map[string]bool{}, map[string]string{}
	var grants []string
	for _, e := range evs {
		if r.Sandbox == "" {
			r.Sandbox, r.Start = e.Sandbox, e.Time
		}
		if e.Time.After(r.End) { // events can arrive out of time order (acceptance carries its start)
			r.End = e.Time
		}
		switch e.Type {
		case audit.GapType:
			r.Incomplete = append(r.Incomplete, fmt.Sprintf("%d event(s) could not be written to the audit log", e.Size))
		case "incomplete":
			r.Incomplete = append(r.Incomplete, e.Reason)
		case "exec":
			r.Execs++
			if IsCheck(e.Command) && e.ExitCode != nil {
				end := e.Time.Add(time.Duration(e.DurationMs) * time.Millisecond)
				r.Checks = append(r.Checks, Check{Seq: e.Seq, Command: e.Command, ExitCode: *e.ExitCode, End: end, Masked: masked(e.Command)})
				if end.After(r.End) {
					r.End = end
				}
			}
		case "session_start":
			r.Network.Mode = e.Mode
			grants = e.Secrets
		case "acceptance":
			r.Acceptance = &Acceptance{At: e.Time, Manifest: e.Manifest, Version: e.Version, Tree: e.Tree, TreeAfter: e.TreeAfter, Results: e.Results, Subject: e.Subject}
		case "revoke":
			r.Revoke = &Revoke{At: e.Time, NetworkMs: e.DurationMs, KillMs: e.RevokeKillMs, Closed: e.Closed, KillUnconfirmed: e.Reason != ""}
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
			for _, n := range e.Secrets {
				uses[n]++
			}
			for leg, g := range tlsGroups(e.TLS) {
				kx[leg+" "+g] = true
				if !strings.Contains(g, "MLKEM") && !strings.Contains(g, "Kyber") {
					classical[k] = leg + " " + g
				}
			}
		case "file":
			if ignoredRE.MatchString(e.Path) {
				continue
			}
			files[e.Path] = true
			if configRE.MatchString(e.Path) {
				r.ConfigEdits = append(r.ConfigEdits, e.Path)
			}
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
	for _, g := range grants {
		name, _, _ := strings.Cut(g, "@")
		r.Secrets = append(r.Secrets, SecretUse{Grant: g, Uses: uses[name]})
	}
	for k := range kx {
		r.Network.KX = append(r.Network.KX, k)
	}
	sort.Strings(r.Network.KX)
	for h, g := range classical {
		r.Network.Classical = append(r.Network.Classical, h+" ("+g+")")
	}
	sort.Strings(r.Network.Classical)
	r.ConfigEdits = dedupe(r.ConfigEdits)

	var fresh []Check
	maskedFresh := 0
	for i := range r.Checks {
		switch {
		case !r.LastWrite.IsZero() && r.Checks[i].End.Before(r.LastWrite):
			r.Checks[i].Stale = true
		case r.Checks[i].Masked && r.Checks[i].ExitCode == 0:
			maskedFresh++ // exit 0 here proves nothing about the check
		default:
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
	case len(fresh) == 0 && maskedFresh > 0:
		r.Verdict = Unverified
		r.Reasons = append(r.Reasons, "the last checks were piped into another command (e.g. | tail), so their pass/fail is unknown")
	case len(fresh) == 0:
		r.Verdict = Unverified
		r.Reasons = append(r.Reasons, "stale green: checks ran, then files changed and nothing re-ran")
	default:
		r.Verdict = Verified
	}
	if a := r.Acceptance; a != nil {
		// The customer's manifest decides; the command-list heuristic above is only a fallback.
		r.Verdict, r.Reasons = Verified, nil
		a.Stale = r.LastWrite.After(a.At)
		failed := []string{}
		for _, c := range a.Results {
			if c.ExitCode != 0 {
				failed = append(failed, c.Name)
			}
		}
		switch {
		case len(failed) > 0:
			r.Verdict = Flagged
			r.Reasons = append(r.Reasons, "acceptance failed: "+strings.Join(failed, ", "))
		case !measured(a.Tree) || !measured(a.TreeAfter):
			r.Verdict = Unverified
			r.Reasons = append(r.Reasons, "the work tree was not measured both before and after the acceptance checks")
		case a.Tree != a.TreeAfter:
			r.Verdict = Flagged
			r.Reasons = append(r.Reasons, "the acceptance checks changed the tree they were checking")
		case a.Stale:
			r.Verdict = Unverified
			r.Reasons = append(r.Reasons, "files changed after acceptance ran (stale green)")
		case len(a.Results) == 0:
			r.Verdict = Unverified
			r.Reasons = append(r.Reasons, "the acceptance manifest has no checks")
		}
	}
	if len(r.Incomplete) > 0 {
		if r.Verdict == Verified {
			r.Verdict = Unverified
		}
		for _, why := range r.Incomplete {
			r.Reasons = append(r.Reasons, "record incomplete: "+why)
		}
	}
	// The claim is checked against the test evidence only (checks and acceptance), not
	// against unrelated flags such as blocked egress: "tests pass" can be true there.
	testVerdict, testReasons := r.Verdict, append([]string(nil), r.Reasons...)
	if n := len(r.Network.Blocked); n > 0 {
		r.Verdict = Flagged
		r.Reasons = append(r.Reasons, fmt.Sprintf("%d blocked egress destination(s), e.g. %s (%s)", n, r.Network.Blocked[0].Host, r.Network.Blocked[0].Reason))
	}
	if len(r.ConfigEdits) > 0 {
		r.Verdict = Flagged
		r.Reasons = append(r.Reasons, "the agent changed agent or CI configuration: "+strings.Join(r.ConfigEdits, ", "))
	}
	if claim != "" && strings.Contains(strings.ToLower(claim), "pass") && testVerdict != Verified {
		why := "the tests were not verified on the final code"
		if len(testReasons) > 0 {
			why = testReasons[0]
		}
		r.Verdict = Flagged
		r.Reasons = append(r.Reasons, fmt.Sprintf("the agent claimed %q, but the record shows: %s", claim, why))
	}
	return r
}

// measured reports whether a tree digest was taken. Older API versions wrote
// "unavailable" when the measurement failed.
func measured(d string) bool { return d != "" && d != "unavailable" }

// Markdown renders the receipt for a pull-request comment.
func (r Receipt) Markdown() string {
	icon := map[string]string{Verified: "✅", Unverified: "⚠️", Flagged: "🔴"}[r.Verdict]
	var b strings.Builder
	fmt.Fprintf(&b, "### %s Cubicle receipt: %s\n\n", icon, r.Verdict)
	for _, s := range r.Reasons {
		fmt.Fprintf(&b, "- %s\n", s)
	}
	fmt.Fprintf(&b, "\nSandbox `%s` · %d commands · %d files changed · %d events, hash chain OK", r.Sandbox, r.Execs, len(r.Files), r.Events)
	if r.ReplayURL != "" {
		fmt.Fprintf(&b, " · [Replay](%s)", r.ReplayURL)
	}
	fmt.Fprintf(&b, "\n\n<details><summary>Full receipt</summary>\n\n```text\n%s```\n</details>\n", r.Text())
	return b.String()
}

// tlsGroups reads the proxy's TLS field: "intercepted; client G; upstream G" or
// "tunnel; TLS1.3 G" / "tunnel; TLS1.2". It returns leg -> group.
func tlsGroups(t string) map[string]string {
	out := map[string]string{}
	parts := strings.Split(t, ";")
	switch strings.TrimSpace(parts[0]) {
	case "intercepted":
		for _, part := range parts[1:] {
			if f := strings.Fields(part); len(f) == 2 {
				out[f[0]] = f[1]
			}
		}
	case "tunnel":
		if len(parts) > 1 {
			f := strings.Fields(parts[1])
			switch {
			case len(f) == 2 && f[0] == "TLS1.3":
				out["server"] = f[1]
			case len(f) == 1 && f[0] == "TLS1.2":
				out["server"] = "TLS1.2"
			}
		}
	}
	return out
}

// summarizeFiles keeps the text receipt readable: installed packages (~/.local) are
// counted, not listed, and at most 12 other paths are shown. The JSON keeps every path.
func summarizeFiles(files []string) string {
	var shown []string
	pkgs := 0
	for _, f := range files {
		if strings.Contains(f, "/.local/") {
			pkgs++
			continue
		}
		shown = append(shown, f)
	}
	more := ""
	if len(shown) > 12 {
		more = fmt.Sprintf(" … and %d more", len(shown)-12)
		shown = shown[:12]
	}
	out := strings.Join(shown, ", ") + more
	if pkgs > 0 {
		if out != "" {
			out += "; "
		}
		out += fmt.Sprintf("%d in installed packages (~/.local)", pkgs)
	}
	return out
}

func dedupe(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

func (r Receipt) Text() string {
	var b strings.Builder
	icon := map[string]string{Verified: "✅", Unverified: "⚠", Flagged: "🔴"}[r.Verdict]
	fmt.Fprintf(&b, "Cubicle receipt · %s · %s\n\n", r.Sandbox, r.End.Sub(r.Start).Round(time.Second))
	fmt.Fprintf(&b, "VERDICT: %s %s\n", icon, r.Verdict)
	for _, s := range r.Reasons {
		fmt.Fprintf(&b, "  - %s\n", s)
	}
	if a := r.Acceptance; a != nil {
		fmt.Fprintf(&b, "\nAcceptance (customer manifest v%d, sha256 %.12s, run by Cubicle on tree %.12s at %s)\n",
			a.Version, a.Manifest, a.Tree, a.At.Format("15:04:05"))
		if sj := a.Subject; sj != nil {
			fmt.Fprintf(&b, "  revision repo %s · PR #%d · head %s · git tree %.12s · files %.12s · review %s\n",
				sj.RepoID, sj.PR, sj.Head, sj.GitTree, sj.FilesSHA256, sj.ReviewID)
		}
		for _, c := range a.Results {
			fmt.Fprintf(&b, "  exit %-3d %-20s %s\n", c.ExitCode, c.Name, c.Command)
		}
	}
	fmt.Fprintf(&b, "\nChecks actually run (%d)\n", len(r.Checks))
	for _, c := range r.Checks {
		tag := ""
		if c.Stale {
			tag = "  (stale: files changed after this)"
		} else if c.Masked {
			tag = "  (exit code hidden by a pipe)"
		}
		fmt.Fprintf(&b, "  exit %-3d %s  %s%s\n", c.ExitCode, c.End.Format("15:04:05"), c.Command, tag)
	}
	if !r.LastWrite.IsZero() {
		fmt.Fprintf(&b, "Last file change   %s\n", r.LastWrite.Format("15:04:05"))
	}
	fmt.Fprintf(&b, "Files changed      %d %s\n", len(r.Files), summarizeFiles(r.Files))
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
	if len(nw.KX) > 0 {
		fmt.Fprintf(&b, "TLS key exchange   %s\n", strings.Join(nw.KX, ", "))
	}
	for _, c := range nw.Classical {
		fmt.Fprintf(&b, "  ⚠ classical-only key exchange: %s\n", c)
	}
	if len(r.Secrets) == 0 {
		fmt.Fprintf(&b, "Secrets            none granted\n")
	}
	for _, u := range r.Secrets {
		fmt.Fprintf(&b, "Secret             %s used in %d request(s) (injected by the proxy; the agent held only a placeholder)\n", u.Grant, u.Uses)
	}
	if rv := r.Revoke; rv != nil {
		cut := fmt.Sprint(rv.NetworkMs)
		if rv.NetworkMs == 0 {
			cut = "<1"
		}
		killed := fmt.Sprintf("pod killed in %d ms", rv.KillMs)
		if rv.KillUnconfirmed {
			killed = "pod kill NOT confirmed"
		}
		fmt.Fprintf(&b, "REVOKED            %s: network and credentials cut in %s ms, %s, %d live connection(s) closed\n",
			rv.At.Format("15:04:05"), cut, killed, rv.Closed)
	}
	if r.ReplayURL != "" {
		fmt.Fprintf(&b, "Replay             %s\n", r.ReplayURL)
	}
	fmt.Fprintf(&b, "Integrity          %d events · hash chain OK\n", r.Events)
	return b.String()
}
