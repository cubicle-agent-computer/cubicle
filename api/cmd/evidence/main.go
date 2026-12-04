// Command evidence renders the Evidence report v0 prototype (HTML) from the live config,
// the escape-suite output and the sandbox audit logs.
// Usage: evidence -escape escape.txt -template sandbox-pool.yaml -policy sandbox-policy.yaml logs/*.jsonl > evidence.html
package main

import (
	"bufio"
	"flag"
	"html/template"
	"os"
	"strings"
	"time"

	"github.com/DattDixit/cubicle/api/audit"
	"github.com/DattDixit/cubicle/api/receipt"
)

type control struct{ Status, ID, Text, Detail string }

func main() {
	esc := flag.String("escape", "", "escape suite output")
	tpl := flag.String("template", "", "sandbox template YAML")
	pol := flag.String("policy", "", "network policy YAML")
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
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	page.Execute(os.Stdout, map[string]any{
		"Date": time.Now().Format("2 Jan 2006"), "Controls": controls, "Pass": pass, "Total": total,
		"Sessions": sessions, "Cmds": cmds, "Checks": checks, "Verdicts": verdicts,
		"Template": read(*tpl), "Policy": read(*pol),
	})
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
                          Network: default-deny (no internet, no cluster, no metadata)
                                                   │ every command + file change
                                                   ▼
                          Audit log: append-only, hash-chained JSONL in your storage (S3 in production)
No vendor control plane. No outbound connection to Cubicle.</div>

<h2>3. Isolation controls (tested, not asserted)</h2>
<p class="sub">Each control is attacked from inside a sandbox and repeated from an unrestricted control pod that must succeed, so a "blocked" result proves the block is real.</p>
<table><tr><th></th><th>ID</th><th>Control</th><th>Evidence</th></tr>
{{range .Controls}}<tr><td class="{{.Status}}">{{.Status}}</td><td>{{.ID}}</td><td>{{.Text}}</td><td class="sub">{{.Detail}}</td></tr>{{end}}</table>

<h2>4. Activity</h2>
<p>{{.Sessions}} sessions in this period. Every session has a receipt computed from the recording, independent of what the agent reported. Logs are hash-chained, so a single edited line fails verification.</p>

<h2>5. Configuration as deployed</h2>
<details open><summary>Sandbox template and warm pool</summary><pre>{{.Template}}</pre></details>
<details><summary>Network policy</summary><pre>{{.Policy}}</pre></details>

<h2>6. Control mapping (to be completed)</h2>
<p class="sub">SOC 2 CC6.1 / CC6.6 / CC7.2, ISO 27001 A.8.16 and A.8.22, and HIPAA §164.312(b) mappings are placeholders for the Evidence v0 work in week 8.</p>
</main></body></html>`))
