package report

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
)

func render(t *testing.T, r Report) string {
	t.Helper()
	var b bytes.Buffer
	if err := HTML(&b, r); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

var decisionRE = regexp.MustCompile(`<span class="badge" id="decision">([A-Z]+)</span>`)

// noNetwork fails if the page could load anything: no scripts, external references or CSS URLs.
func noNetwork(t *testing.T, name, page string) {
	t.Helper()
	for _, bad := range []string{"<script", "src=", "url(", "@import", "http://", "https://", "<link", "<iframe", "<img", "tabindex", "<form"} {
		if strings.Contains(strings.ToLower(page), bad) {
			t.Errorf("%s: page contains %q", name, bad)
		}
	}
	if !strings.Contains(page, `content="default-src 'none'; style-src 'unsafe-inline'`) {
		t.Errorf("%s: no restrictive Content-Security-Policy", name)
	}
}

func TestRenderFiveStates(t *testing.T) {
	out := os.Getenv("CUBICLE_REPORT_SAMPLES") // write the pages for a browser check
	for name, in := range states(t) {
		r := Build(in)
		page := render(t, r)
		m := decisionRE.FindStringSubmatch(page)
		if m == nil || m[1] != r.Decision || !strings.Contains(page, `class="result d-`+r.Decision+`"`) {
			t.Errorf("%s: page decision %v, JSON decision %s", name, m, r.Decision)
		}
		if !strings.Contains(page, "As of 2026-12-20 10:05:00 UTC") || !strings.Contains(page, "Next: ") {
			t.Errorf("%s: no as-of time or next action", name)
		}
		if got := strings.Contains(page, "<table>"); got != (r.CheckList != nil) {
			t.Errorf("%s: check table shown %v with %d results", name, got, len(r.CheckList))
		}
		noNetwork(t, name, page)
		if out != "" {
			os.WriteFile(filepath.Join(out, name+".html"), []byte(page), 0o600)
		}
	}
}

func TestRenderEscapesProofText(t *testing.T) {
	k, pub := keys(t)
	nasty := `<script>alert("x")</script> & 'quote' ` + strings.Repeat("very-long-check-name-", 8)
	r := good()
	r.results = []audit.CheckResult{{Name: nasty, Command: `echo "</code><b>bold</b>" && rm -rf / <x>`, ExitCode: 0}, approved[1]}
	page := render(t, Build(inputs(r.sign(t, k), pub)))
	if strings.Contains(page, "<script>") || strings.Contains(page, "<b>bold</b>") || strings.Contains(page, "<x>") {
		t.Fatal("proof text rendered as markup")
	}
	for _, want := range []string{"&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt; &amp; &#39;quote&#39;", "&lt;/code&gt;&lt;b&gt;bold&lt;/b&gt;", "&amp;&amp; rm -rf / &lt;x&gt;"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing escaped text %q", want)
		}
	}
	noNetwork(t, "nasty", page)
}

func TestInlineCode(t *testing.T) {
	for in, want := range map[string]string{
		"a `b<` c":    "a <code>b&lt;</code> c",
		"odd ` quote": "odd ` quote",
		"``":          "<code></code>",
		"x & `y` `z`": "x &amp; <code>y</code> <code>z</code>",
	} {
		if got := string(inlineCode(in)); got != want {
			t.Errorf("inlineCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIdentEscapes(t *testing.T) {
	for _, s := range []string{`<b>"x"</b>`, `<script>alert(1)</script>&&&&&&&&`} {
		if got := string(ident(s)); strings.Contains(got, "<b>") || strings.Contains(got, "<script>") || !strings.Contains(got, "&lt;") {
			t.Errorf("ident(%q) = %q", s, got)
		}
	}
}

func TestRenderComparisonAndReplay(t *testing.T) {
	k, pub := keys(t)
	in := inputs(good().sign(t, k), pub)
	in.Baseline = good().failing("empty").at(headA).sign(t, k)
	r := Build(in)
	r.Replay = &Replay{File: "review.replay.html", Source: "verification", Note: "A separate local log."}
	page := render(t, r)
	for _, want := range []string{"<strong>Fixed.</strong>", `class="c-recovered">recovered`, `<a href="review.replay.html">Open the local replay</a> (verification)`} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	r.Replay = nil
	if page := render(t, r); !strings.Contains(page, "No local replay was given") {
		t.Error("no message without a replay")
	}
}
