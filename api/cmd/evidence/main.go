// Command evidence renders the Evidence report v0 prototype (HTML) from the live config,
// the escape-suite output and the sandbox audit logs.
// Usage: evidence -escape escape.txt -template sandbox-pool.yaml -policy sandbox-policy.yaml -egress egress.yaml logs/*.jsonl > evidence.html
package main

import (
	"bufio"
	"flag"
	"fmt"
	"html/template"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

type control struct{ Status, ID, Text, Detail string }

func main() {
	esc := flag.String("escape", "", "escape suite output")
	tpl := flag.String("template", "", "sandbox template YAML")
	pol := flag.String("policy", "", "network policy YAML")
	egr := flag.String("egress", "", "egress proxy deployment YAML")
	flag.Parse()
	var controls []control
	pass, total := 0, 0
	if f, err := os.Open(*esc); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) > 2 && (fs[0] == "PASS" || fs[0] == "FAIL" || fs[0] == "SKIP" || fs[0] == "XFAIL") {
				line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), fs[0]))
				line = strings.TrimSpace(strings.TrimPrefix(line, fs[1]))
				text, detail := line, ""
				if len(line) > 40 {
					text, detail = strings.TrimSpace(line[:40]), strings.TrimSpace(line[40:])
				}
				controls = append(controls, control{fs[0], fs[1], text, detail})
				if fs[0] == "PASS" || fs[0] == "FAIL" {
					total++
				}
				if fs[0] == "PASS" {
					pass++
				}
			}
		}
	}
	verdicts := map[string]int{}
	sessions, cmds, checks := 0, 0, 0
	var sum summary
	reasons := map[string]int{}
	for _, p := range flag.Args() {
		evs, err := audit.Read(p)
		if err != nil {
			verdicts["INTEGRITY FAILURE"]++
			continue
		}
		r := receipt.Build(evs, "")
		sessions++
		cmds += r.Execs
		checks += len(r.Checks)
		verdicts[r.Verdict]++
		sum.add(r, reasons)
	}
	sum.finish(reasons, sessions)
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	page.Execute(os.Stdout, map[string]any{
		"Date": time.Now().Format("2 Jan 2006"), "Controls": controls, "Pass": pass, "Total": total,
		"Sessions": sessions, "Cmds": cmds, "Checks": checks, "Verdicts": verdicts,
		"Template": read(*tpl), "Policy": read(*pol), "Egress": read(*egr), "S": sum, "Mapping": mapping,
	})
}

// summary is the receipt roll-up for the report period (RECEIPTS.md §2.5, week 8).
type summary struct {
	StaleGreen, ClaimFlags, Accepted, AcceptPassed int
	Reached, Blocked, Learned                      int
	Hosts                                          []string
	BlockedHosts                                   []string
	SecretUses, Revokes                            int
	RevokeMaxMs                                    int64
	ConfigEdits                                    int
	StaleRate                                      string
	Reasons                                        []reasonCount
	hosts, blocked                                 map[string]bool
}

type reasonCount struct {
	Reason string
	N      int
}

func (s *summary) add(r receipt.Receipt, reasons map[string]int) {
	if s.hosts == nil {
		s.hosts, s.blocked = map[string]bool{}, map[string]bool{}
	}
	for _, why := range r.Reasons {
		switch {
		case strings.Contains(why, "stale green"):
			s.StaleGreen++
			reasons["stale green (checks passed, then files changed)"]++
		case strings.Contains(why, "the agent claimed"):
			s.ClaimFlags++
			reasons["agent's claim contradicted by the record"]++
		case strings.Contains(why, "blocked egress"):
			reasons["blocked egress attempt"]++
		case strings.Contains(why, "agent or CI configuration"):
			reasons["agent edited agent/CI configuration"]++
		case strings.Contains(why, "failed"):
			reasons["a check failed on the final code"]++
		case strings.Contains(why, "no tests"):
			reasons["no checks run"]++
		default:
			reasons[why]++
		}
	}
	for _, h := range r.Network.Allowed {
		s.Reached += h.Attempts
		s.hosts[h.Host] = true
	}
	for _, h := range r.Network.Learned {
		s.Learned += h.Attempts
		s.hosts[h.Host] = true
	}
	for _, h := range r.Network.Blocked {
		s.Blocked += h.Attempts
		s.blocked[h.Host] = true
	}
	for _, u := range r.Secrets {
		s.SecretUses += u.Uses
	}
	if r.Revoke != nil {
		s.Revokes++
		if r.Revoke.NetworkMs > s.RevokeMaxMs {
			s.RevokeMaxMs = r.Revoke.NetworkMs
		}
	}
	if r.Acceptance != nil {
		s.Accepted++
		if r.Verdict == receipt.Verified {
			s.AcceptPassed++
		}
	}
	if len(r.ConfigEdits) > 0 {
		s.ConfigEdits++
	}
}

func (s *summary) finish(reasons map[string]int, sessions int) {
	for h := range s.hosts {
		s.Hosts = append(s.Hosts, h)
	}
	for h := range s.blocked {
		s.BlockedHosts = append(s.BlockedHosts, h)
	}
	sort.Strings(s.Hosts)
	sort.Strings(s.BlockedHosts)
	for k, v := range reasons {
		s.Reasons = append(s.Reasons, reasonCount{k, v})
	}
	sort.Slice(s.Reasons, func(i, j int) bool { return s.Reasons[i].N > s.Reasons[j].N })
	s.StaleRate = "n/a"
	if sessions > 0 {
		s.StaleRate = fmt.Sprintf("%.0f%%", 100*float64(s.StaleGreen)/float64(sessions))
	}
}

// mapping is a DRAFT mapping of Cubicle's tested controls to common frameworks. It has not
// been reviewed by an auditor; it tells a reviewer where to look, not that a control is met.
var mapping = [][4]string{
	{"Isolation (E01–E11)", "gVisor guest kernel, non-root, no capabilities, no Kubernetes token, cluster unreachable", "SOC 2 CC6.1, CC6.8 · ISO 27001 A.8.22 (segregation of networks)", "Escape suite, section 3"},
	{"Egress control (E13–E18)", "Default-deny; allowlist through the egress proxy; private and metadata addresses refused", "SOC 2 CC6.6 · ISO 27001 A.8.20, A.8.22", "Escape suite, network activity in section 4"},
	{"Credential handling", "Secrets injected by the proxy for one host; the agent holds a placeholder", "SOC 2 CC6.1, CC6.7 · ISO 27001 A.5.17, A.8.24", "Secret uses in section 4"},
	{"Activity logging", "Hash-chained log of every command, file change and connection", "SOC 2 CC7.2 · ISO 27001 A.8.15, A.8.16 · HIPAA §164.312(b)", "Sections 4 and 5"},
	{"Response", "Revoke cuts network and credentials, then kills the sandbox; time recorded", "SOC 2 CC7.4 · ISO 27001 A.5.26", "Revokes in section 4"},
	{"Change verification", "Receipts: checks re-run on the final code; customer acceptance manifest", "SOC 2 CC8.1 · ISO 27001 A.8.32", "Receipt summary, section 4"},
}

var page = template.Must(template.New("e").Parse(`<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Cubicle Evidence Report</title>
<style>
:root{--bg:#fff;--fg:#1c1917;--mut:#78716c;--line:#e7e5e4;--ok:#15803d;--bad:#b91c1c;--card:#fafaf9}
@media (prefers-color-scheme:dark){:root{--bg:#1c1917;--fg:#f5f5f4;--mut:#a8a29e;--line:#44403c;--ok:#4ade80;--bad:#f87171;--card:#292524}}
body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.55 system-ui,sans-serif}
main{max-width:860px;margin:0 auto;padding:28px 16px}
h1{font-size:22px;margin:0}h2{font-size:16px;margin:28px 0 8px;border-bottom:1px solid var(--line);padding-bottom:4px}
.sub{color:var(--mut)}.draft{display:inline-block;border:1px solid var(--line);border-radius:4px;padding:0 6px;font-size:12px;color:var(--mut)}
table{border-collapse:collapse;width:100%;font-size:14px}td,th{border-bottom:1px solid var(--line);padding:6px 8px;text-align:left;vertical-align:top}
.PASS{color:var(--ok);font-weight:600}.FAIL{color:var(--bad);font-weight:600}.SKIP,.XFAIL{color:var(--mut)}
.kpi{display:flex;gap:12px;flex-wrap:wrap}.kpi div{background:var(--card);border:1px solid var(--line);border-radius:8px;padding:10px 14px;min-width:120px}
.kpi b{display:block;font-size:22px}pre{background:var(--card);border:1px solid var(--line);border-radius:8px;padding:10px;font-size:12px;overflow:auto}
.flow{font:13px ui-monospace,monospace;background:var(--card);border:1px solid var(--line);border-radius:8px;padding:12px;white-space:pre;overflow:auto}
@media print{details{display:none}}
</style></head><body><main>
<h1>Evidence Report: AI agent sandboxes</h1>
<div class="sub">Generated {{.Date}} from the live configuration and recorded activity · <span class="draft">DRAFT v0, prototype</span></div>

<h2>1. Summary</h2>
<div class="kpi"><div><b>{{.Pass}}/{{.Total}}</b>isolation controls passing</div><div><b>{{.Sessions}}</b>agent sessions recorded</div><div><b>{{.Cmds}}</b>commands</div><div><b>{{.Checks}}</b>tests/checks run</div></div>
<p>Receipt verdicts: {{range $k, $v := .Verdicts}}<b>{{$k}}</b> {{$v}} &nbsp; {{end}}</p>

<h2>2. Architecture and data flow</h2>
<div class="flow">Agent (Claude Code, SDK) ──MCP / HTTPS + API key──▶ Cubicle control API (in your account)
                                                   │ claims from warm pool, waits for isolation
                                                   ▼
                          Sandbox: gVisor guest kernel · non-root · no capabilities · no K8s token
                          Network: default-deny; only exit is the egress proxy (allowlist per sandbox,
                                   private/metadata addresses refused, secrets injected per host)
                                                   │ every command + file change
                                                   ▼
                          Audit log: append-only, hash-chained JSONL in your storage (S3 in production)
No vendor control plane. No outbound connection to Cubicle.</div>

<h2>3. Isolation controls (tested, not asserted)</h2>
<p class="sub">Each control is attacked from inside a sandbox and repeated from an unrestricted control pod that must succeed, so a "blocked" result proves the block is real.</p>
<table><tr><th></th><th>ID</th><th>Control</th><th>Evidence</th></tr>
{{range .Controls}}<tr><td class="{{.Status}}">{{.Status}}</td><td>{{.ID}}</td><td>{{.Text}}</td><td class="sub">{{.Detail}}</td></tr>{{end}}</table>

<h2>4. Activity and receipts</h2>
<p>{{.Sessions}} sessions in this period. Every session has a receipt computed from the recording, independent of what the agent reported. Logs are hash-chained, so a single edited line fails verification.</p>
<div class="kpi"><div><b>{{.S.StaleRate}}</b>stale-green rate</div><div><b>{{.S.ClaimFlags}}</b>false "tests pass" claims caught</div><div><b>{{.S.AcceptPassed}}/{{.S.Accepted}}</b>acceptance runs passed</div><div><b>{{.S.Blocked}}</b>egress attempts blocked</div><div><b>{{.S.SecretUses}}</b>secret injections (never visible to agents)</div><div><b>{{.S.Revokes}}</b>revokes{{if .S.Revokes}} (max {{.S.RevokeMaxMs}} ms to cut){{end}}</div></div>
{{if .S.Reasons}}<table><tr><th>Why a receipt was not VERIFIED</th><th>Sessions</th></tr>{{range .S.Reasons}}<tr><td>{{.Reason}}</td><td>{{.N}}</td></tr>{{end}}</table>{{end}}
<p class="sub">Destinations reached: {{range .S.Hosts}}{{.}} {{else}}none{{end}}<br>Destinations blocked: {{range .S.BlockedHosts}}{{.}} {{else}}none{{end}}{{if .S.ConfigEdits}}<br>Sessions where the agent edited agent or CI configuration: {{.S.ConfigEdits}}{{end}}</p>

<h2>5. Configuration as deployed</h2>
<details open><summary>Sandbox template and warm pool</summary><pre>{{.Template}}</pre></details>
<details><summary>Network policy</summary><pre>{{.Policy}}</pre></details>
{{if .Egress}}<details><summary>Egress proxy</summary><pre>{{.Egress}}</pre></details>{{end}}

<h2>6. Control mapping <span class="draft">DRAFT, not reviewed by an auditor</span></h2>
<p class="sub">Where a reviewer can find evidence for each framework control. It is a pointer, not a claim that a control is met.</p>
<table><tr><th>Area</th><th>What Cubicle does</th><th>Framework references</th><th>Evidence</th></tr>
{{range .Mapping}}<tr><td>{{index . 0}}</td><td>{{index . 1}}</td><td>{{index . 2}}</td><td class="sub">{{index . 3}}</td></tr>{{end}}</table>
</main></body></html>`))
