// Package learn is Learning mode v0: it proposes an egress allowlist from what sandboxes
// actually tried to reach, so a policy starts from observed runs instead of guesses.
package learn

import (
	"sort"
	"strconv"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
)

type Host struct {
	Host     string `json:"host"` // "pypi.org", or "host:port" for ports other than 80/443
	Attempts int    `json:"attempts"`
	Bytes    int64  `json:"bytes"`
	Sessions int    `json:"sessions"`
	Seen     string `json:"seen"` // allowed | learned | blocked (the strictest outcome seen)
}

// Proposal is a suggested allowlist plus what it leaves out. A human approves it; nothing
// is applied automatically. Blocked-for-cause attempts (private addresses, unregistered)
// are never proposed: no allowlist entry could make them legitimate.
type Proposal struct {
	Allow    []string `json:"allow"`
	Hosts    []Host   `json:"hosts"`
	Refused  []Host   `json:"refused"` // blocked for a reason an allowlist can't change
	Sessions int      `json:"sessions"`
}

func key(e audit.Event) string {
	if e.Port == 80 || e.Port == 443 {
		return e.Host
	}
	return e.Host + ":" + strconv.Itoa(e.Port)
}

// Propose merges one or more sessions' audit events.
func Propose(sessions ...[]audit.Event) Proposal {
	hosts, refused := map[string]*Host{}, map[string]*Host{}
	var p Proposal
	for _, evs := range sessions {
		p.Sessions++
		seen := map[string]bool{}
		for _, e := range evs {
			if e.Type != "network" {
				continue
			}
			m := hosts
			if e.Decision == "blocked" && e.Reason != "not on the allowlist" {
				m = refused
			}
			k := key(e)
			h := m[k]
			if h == nil {
				h = &Host{Host: k, Seen: e.Decision}
				m[k] = h
			}
			h.Attempts++
			h.Bytes += e.BytesUp + e.BytesDown
			if !seen[k] {
				seen[k] = true
				h.Sessions++
			}
			if rank(e.Decision) > rank(h.Seen) {
				h.Seen = e.Decision
			}
		}
	}
	p.Allow = []string{}
	for k, h := range hosts {
		p.Allow = append(p.Allow, k)
		p.Hosts = append(p.Hosts, *h)
	}
	for _, h := range refused {
		p.Refused = append(p.Refused, *h)
	}
	sort.Strings(p.Allow)
	sort.Slice(p.Hosts, func(i, j int) bool { return p.Hosts[i].Host < p.Hosts[j].Host })
	sort.Slice(p.Refused, func(i, j int) bool { return p.Refused[i].Host < p.Refused[j].Host })
	return p
}

func rank(d string) int { return map[string]int{"allowed": 0, "learned": 1, "blocked": 2}[d] }
