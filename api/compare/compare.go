// Package compare puts a baseline and a candidate session side by side (release tests,
// model swaps): same task, same acceptance manifest, two runs. It reports regressions.
package compare

import (
	"fmt"
	"strings"

	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

type Row struct{ What, Base, Cand, Note string }

type Result struct {
	Rows        []Row
	Regressions []string
}

func rank(v string) int {
	return map[string]int{receipt.Verified: 2, receipt.Unverified: 1, receipt.Flagged: 0}[v]
}

func Compare(base, cand receipt.Receipt) Result {
	var res Result
	add := func(what, b, c, note string) { res.Rows = append(res.Rows, Row{what, b, c, note}) }
	note := ""
	if rank(cand.Verdict) < rank(base.Verdict) {
		note = "REGRESSION"
		res.Regressions = append(res.Regressions, fmt.Sprintf("verdict %s -> %s", base.Verdict, cand.Verdict))
	}
	add("verdict", base.Verdict, cand.Verdict, note)
	if (base.Acceptance == nil) != (cand.Acceptance == nil) {
		add("acceptance", fmt.Sprint(base.Acceptance != nil), fmt.Sprint(cand.Acceptance != nil), "only one run has a manifest")
	}
	if base.Acceptance != nil && cand.Acceptance != nil {
		if base.Acceptance.Manifest != cand.Acceptance.Manifest {
			add("manifest", base.Acceptance.Manifest[:12], cand.Acceptance.Manifest[:12], "different manifests: not comparable")
			res.Regressions = append(res.Regressions, "the two runs used different acceptance manifests")
		}
		bc := map[string]int{}
		for _, c := range base.Acceptance.Results {
			bc[c.Name] = c.ExitCode
		}
		for _, c := range cand.Acceptance.Results {
			b, ok := bc[c.Name]
			n := ""
			if ok && b == 0 && c.ExitCode != 0 {
				n = "REGRESSION"
				res.Regressions = append(res.Regressions, "acceptance check now fails: "+c.Name)
			} else if ok && b != 0 && c.ExitCode == 0 {
				n = "fixed"
			}
			add("  "+c.Name, exit(b, ok), exit(c.ExitCode, true), n)
		}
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
	} else {
		fmt.Fprintf(&b, "\n%d regression(s):\n", len(r.Regressions))
		for _, s := range r.Regressions {
			fmt.Fprintf(&b, "  - %s\n", s)
		}
	}
	return b.String()
}
