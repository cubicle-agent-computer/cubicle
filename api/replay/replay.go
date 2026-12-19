// Package replay renders a sandbox audit log as a self-contained HTML timeline (Replay v0).
package replay

import (
	"fmt"
	"html/template"
	"io"
	"path"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

type row struct {
	At, Kind, Text, Detail, Class string
}

// Render writes the Replay page for evs. claim is the agent's own summary (optional).
func Render(w io.Writer, evs []audit.Event, claim string) error {
	rc := receipt.Build(evs, claim)
	var rows []row
	var t0 time.Time
	for _, e := range evs {
		if t0.IsZero() {
			t0 = e.Time
		}
		at := fmt.Sprintf("+%.1fs", e.Time.Sub(t0).Seconds())
		switch e.Type {
		case "session_start":
			net := "no network"
			if e.Mode != "" {
				net = fmt.Sprintf("egress %s, allow %v", e.Mode, e.Allow)
			}
			rows = append(rows, row{at, "session", "Sandbox handed out (isolated, " + net + ")", strings.Join(e.Secrets, ", "), "muted"})
		case "session_end":
			rows = append(rows, row{at, "session", "Sandbox destroyed", "", "muted"})
		case "exec":
			cls, what := "ok", "Ran a command"
			if receipt.IsCheck(e.Command) {
				what = "Ran a check"
			}
			if e.Actor == "cubicle" {
				what = "Acceptance check \"" + e.Name + "\" (run by Cubicle)"
			}
			exit := "?" // optional in the audit type: an exec whose result wasn't recorded
			if e.ExitCode == nil || *e.ExitCode != 0 {
				cls = "bad"
			}
			if e.ExitCode != nil {
				exit = fmt.Sprint(*e.ExitCode)
			}
			rows = append(rows, row{at, "command", what, fmt.Sprintf("$ %s  →  exit %s · %d ms · %d bytes out", e.Command, exit, e.DurationMs, e.StdoutBytes), cls})
		case "file":
			if strings.Contains(e.Path, "__pycache__") || strings.HasSuffix(e.Path, ".pyc") {
				continue
			}
			rows = append(rows, row{at, "file", strings.ToUpper(e.Change[:1]) + e.Change[1:] + " " + path.Base(e.Path), e.Path, "file"})
		case "network":
			cls, what := "ok", "Reached "
			switch e.Decision {
			case "blocked":
				cls, what = "bad", "Blocked "
			case "learned":
				cls, what = "warn", "Reached (learn mode) "
			}
			d := fmt.Sprintf("%s %s:%d · %d B up / %d B down · %d ms", e.Method, e.Host, e.Port, e.BytesUp, e.BytesDown, e.DurationMs)
			if e.Reason != "" {
				d += " · " + e.Reason
			}
			if len(e.Secrets) > 0 {
				d += " · secret injected: " + strings.Join(e.Secrets, ", ")
			}
			rows = append(rows, row{at, "network", what + e.Host, d, cls})
		case "revoke":
			rows = append(rows, row{at, "revoke", "REVOKED by an operator", fmt.Sprintf("network and credentials cut in %d ms · pod killed in %d ms · %d live connection(s) closed", e.DurationMs, e.RevokeKillMs, e.Closed), "bad"})
		case "acceptance":
			rows = append(rows, row{at, "acceptance", "Acceptance manifest run", fmt.Sprintf("manifest v%d sha256 %.12s · tree %.12s", e.Version, e.Manifest, e.Tree), "muted"})
		}
	}
	return page.Execute(w, map[string]any{"R": rc, "Rows": rows, "Text": rc.Text(),
		"Class": map[string]string{receipt.Verified: "ok", receipt.Unverified: "warn", receipt.Flagged: "bad"}[rc.Verdict]})
}

var page = template.Must(template.New("p").Parse(`<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Cubicle Replay</title>
<style>
:root{--bg:#fafaf9;--fg:#1c1917;--mut:#78716c;--line:#e7e5e4;--ok:#15803d;--warn:#b45309;--bad:#b91c1c;--card:#fff;--file:#1d4ed8}
@media (prefers-color-scheme:dark){:root{--bg:#1c1917;--fg:#f5f5f4;--mut:#a8a29e;--line:#44403c;--ok:#4ade80;--warn:#fbbf24;--bad:#f87171;--card:#292524;--file:#93c5fd}}
body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.5 system-ui,sans-serif}
main{max-width:900px;margin:0 auto;padding:24px 16px}
h1{font-size:20px;margin:0 0 4px}.sub{color:var(--mut);margin-bottom:20px}
.verdict{border:1px solid var(--line);border-left:6px solid var(--c);background:var(--card);padding:14px 16px;border-radius:8px;margin-bottom:24px}
.verdict b{color:var(--c);font-size:18px}.ok{--c:var(--ok)}.warn{--c:var(--warn)}.bad{--c:var(--bad)}
ol{list-style:none;padding:0;margin:0;border-left:2px solid var(--line)}
li{position:relative;padding:8px 0 8px 20px}
li:before{content:"";position:absolute;left:-7px;top:14px;width:12px;height:12px;border-radius:50%;background:var(--c,var(--mut))}
li.file{--c:var(--file)}li.warn{--c:var(--warn)}li.muted{--c:var(--mut);color:var(--mut)}
.at{color:var(--mut);font:12px ui-monospace,monospace;margin-right:8px}
.d{font:13px ui-monospace,monospace;color:var(--mut);overflow-wrap:anywhere}
li.bad .d{color:var(--bad)}
details{margin-top:24px}pre{background:var(--card);border:1px solid var(--line);padding:12px;border-radius:8px;overflow:auto;font-size:12px}
</style></head><body><main>
<h1>Replay · {{.R.Sandbox}}</h1>
<div class="sub">{{len .Rows}} steps · {{.R.Events}} recorded events · hash chain verified · recorded from the sandbox itself, not from the agent's report</div>
<div class="verdict {{.Class}}"><b>{{.R.Verdict}}</b>{{range .R.Reasons}}<div>{{.}}</div>{{end}}{{if .R.Claim}}<div class="d">Agent said: “{{.R.Claim}}”</div>{{end}}</div>
<ol>{{range .Rows}}<li class="{{.Class}}"><span class="at">{{.At}}</span>{{.Text}}{{if .Detail}}<div class="d">{{.Detail}}</div>{{end}}</li>{{end}}</ol>
<details><summary>Receipt (text)</summary><pre>{{.Text}}</pre></details>
</main></body></html>`))
