// Package compare puts a baseline and a candidate session side by side (release tests,
// model swaps): same task, same acceptance manifest, two runs. It reports regressions.
package compare

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

type Row struct{ What, Base, Cand, Note string }

type Result struct {
	Rows        []Row
	Regressions []string
	// Observational is set when neither run has an acceptance manifest: the comparison then
	// rests on the agents' own logs, not on checks Cubicle ran, so it can't back a release.
	Observational bool
	// CandidateVerdict is repeated in Text: "no regressions" can still mean both runs failed.
	CandidateVerdict string
}

func rank(v string) int {
	return map[string]int{receipt.Verified: 2, receipt.Unverified: 1, receipt.Flagged: 0}[v]
}

// Options change what counts as comparable.
type Options struct {
	// RequireAcceptance fails the comparison unless both runs carry an acceptance manifest.
	// Release callers should set it.
	RequireAcceptance bool
}

// Compare compares two runs with default options.
func Compare(base, cand receipt.Receipt) Result { return CompareWith(base, cand, Options{}) }

// CompareWith compares two runs. A changed or missing manifest, or a check result that is
// missing, added or duplicated on either side, makes the pair incomparable, which is
// reported as a regression: a release can't be judged on incomplete evidence.
func CompareWith(base, cand receipt.Receipt, o Options) Result {
	res := Result{CandidateVerdict: cand.Verdict}
	add := func(what, b, c, note string) { res.Rows = append(res.Rows, Row{what, b, c, note}) }
	fail := func(s string) { res.Regressions = append(res.Regressions, s) }
	note := ""
	if rank(cand.Verdict) < rank(base.Verdict) {
		note = "REGRESSION"
		fail(fmt.Sprintf("verdict %s -> %s", base.Verdict, cand.Verdict))
	}
	add("verdict", base.Verdict, cand.Verdict, note)
	ba, ca := base.Acceptance, cand.Acceptance
	switch {
	case ba == nil && ca == nil:
		res.Observational = true
		add("acceptance", "none", "none", "observational: no manifest on either run")
		if o.RequireAcceptance {
			fail("neither run has an acceptance manifest")
		}
	case ba == nil || ca == nil:
		add("acceptance", fmt.Sprint(ba != nil), fmt.Sprint(ca != nil), "only one run has a manifest: not comparable")
		fail("only one run has an acceptance manifest")
	case !digest(ba.Manifest) || !digest(ca.Manifest):
		add("manifest", fmt.Sprintf("%.12s", ba.Manifest), fmt.Sprintf("%.12s", ca.Manifest), "manifest digest not recorded: not comparable")
		fail("an acceptance run has no manifest digest")
	default:
		if ba.Manifest != ca.Manifest {
			add("manifest", fmt.Sprintf("%.12s", ba.Manifest), fmt.Sprintf("%.12s", ca.Manifest), "different manifests: not comparable")
			fail("the two runs used different acceptance manifests")
		}
		compareResults(ba.Results, ca.Results, add, fail)
	}
	add("commands", fmt.Sprint(base.Execs), fmt.Sprint(cand.Execs), "")
	add("checks run", fmt.Sprint(len(base.Checks)), fmt.Sprint(len(cand.Checks)), "")
	add("files changed", fmt.Sprint(len(base.Files)), fmt.Sprint(len(cand.Files)), "")
	add("duration", base.End.Sub(base.Start).Round(1e9).String(), cand.End.Sub(cand.Start).Round(1e9).String(), "")
	nb, nc := len(base.Network.Blocked), len(cand.Network.Blocked)
	n2 := ""
	if nc > nb {
		n2 = "more blocked egress"
		res.Regressions = append(res.Regressions, fmt.Sprintf("blocked egress destinations %d -> %d", nb, nc))
	}
	add("blocked egress", fmt.Sprint(nb), fmt.Sprint(nc), n2)
	return res
}

// compareResults pairs check results by name. Rows follow the baseline's order, then checks
// only the candidate has, so the output is stable.
func compareResults(base, cand []audit.CheckResult, add func(what, b, c, note string), fail func(string)) {
	index := func(rs []audit.CheckResult, side string) map[string]int {
		m := map[string]int{}
		for _, c := range rs {
			if _, dup := m[c.Name]; dup {
				fail(fmt.Sprintf("%s has more than one result for check %q", side, c.Name))
			}
			m[c.Name] = c.ExitCode
		}
		return m
	}
	bm, cm := index(base, "baseline"), index(cand, "candidate")
	seen := map[string]bool{}
	row := func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		b, bok := bm[name]
		c, cok := cm[name]
		n := ""
		switch {
		case !cok:
			n = "MISSING"
			fail("candidate has no result for check " + strconv.Quote(name))
		case !bok:
			n = "ADDED"
			fail("baseline has no result for check " + strconv.Quote(name) + ": not comparable")
		case b == 0 && c != 0:
			n = "REGRESSION"
			fail("acceptance check now fails: " + name)
		case b != 0 && c == 0:
			n = "fixed"
		}
		add("  "+name, exit(b, bok), exit(c, cok), n)
	}
	for _, c := range base {
		row(c.Name)
	}
	for _, c := range cand {
		row(c.Name)
	}
}

func exit(c int, ok bool) string {
	if !ok {
		return "-"
	}
	return fmt.Sprintf("exit %d", c)
}

func (r Result) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-22s %-14s %-14s %s\n", "", "baseline", "candidate", "")
	for _, row := range r.Rows {
		fmt.Fprintf(&b, "%-22s %-14s %-14s %s\n", row.What, row.Base, row.Cand, row.Note)
	}
	if len(r.Regressions) == 0 {
		b.WriteString("\nNo regressions.\n")
		if r.CandidateVerdict != receipt.Verified {
			fmt.Fprintf(&b, "The candidate is %s: no regression is not a pass. Check its own receipt.\n", r.CandidateVerdict)
		}
	} else {
		fmt.Fprintf(&b, "\n%d regression(s):\n", len(r.Regressions))
		for _, s := range r.Regressions {
			fmt.Fprintf(&b, "  - %s\n", s)
		}
	}
	return b.String()
}

// digest reports whether a manifest digest was recorded. An empty one never makes two
// runs comparable (review finding 6: imported or incomplete records).
func digest(m string) bool { return strings.TrimSpace(m) != "" }
