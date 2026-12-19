package mutate

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

func TestParseDiff(t *testing.T) {
	d, err := parseDiff(`diff --git a/pages.py b/pages.py
index 1..2 100644
--- a/pages.py
+++ b/pages.py
@@ -2 +2 @@ def next_token(page):
-    return page[-1]
+    return page[-1] if page else None
@@ -9,0 +10,2 @@
+x = 1
+--- not a header
diff --git a/README.md b/README.md
--- a/README.md
+++ b/README.md
@@ -1 +1 @@
-# a
+# b
diff --git a/old.py b/old.py
--- a/old.py
+++ /dev/null
@@ -1,2 +0,0 @@
--- a line that looks like a header
-y = 2
diff --git a/pkg/m.py b/pkg/m.py
--- a/pkg/m.py
+++ b/pkg/m.py
@@ -4,2 +3,0 @@
-a = 1
-b = 2
@@ -7 +6 @@
-c = 3
\ No newline at end of file
+c = 4
\ No newline at end of file
`)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]int{"pages.py": {2, 10, 11}, "pkg/m.py": {6}}
	if !reflect.DeepEqual(d.Targets, want) {
		t.Errorf("targets %v, want %v", d.Targets, want)
	}
	if got := d.Removed["pages.py"]; !reflect.DeepEqual(got, []string{"    return page[-1]"}) {
		t.Errorf("removed %q", got)
	}
	if got := d.Removed["pkg/m.py"]; !reflect.DeepEqual(got, []string{"a = 1", "b = 2", "c = 3"}) {
		t.Errorf("removed %q", got)
	}
	if _, ok := d.Removed["old.py"]; ok {
		t.Error("a deleted file has no lines to compare with")
	}
	for name, bad := range map[string]string{
		"quoted path":    "--- a/x.py\n+++ \"b/\\tx.py\"\n",
		"cut hunk":       "--- a/x.py\n+++ b/x.py\n@@ -1,2 +1,2 @@\n-a\n+b\n",
		"stray line":     "--- a/x.py\n+++ b/x.py\n@@ -1 +1 @@\n a\n-a\n+b\n",
		"cut, no EOL":    "--- a/x.py\n+++ b/x.py\n@@ -1,2 +1,2 @@\n-a\n+b",
		"bad header":     "--- a/x.py\n+++ b/x.py\n@@ -x +1 @@\n",
		"too many lines": "--- a/x.py\n+++ b/x.py\n@@ -0,0 +1,1001 @@\n" + strings.Repeat("+x\n", 1001),
	} {
		if _, err := parseDiff(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// runEngine runs engine.py on the host, as the sandbox would, in a temporary workdir.
func runEngine(t *testing.T, files map[string]string, targets map[string][]int, checks []map[string]string, max int) (engineReport, int) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	work := t.TempDir()
	req := map[string]any{"workdir": work, "checks": checks, "targets": targets, "check_timeout_s": 2, "max_mutants": max}
	var fs []map[string]string
	for p, c := range files {
		fs = append(fs, map[string]string{"path": p, "b64": base64.StdEncoding.EncodeToString([]byte(c))})
	}
	req["files"] = fs
	in, _ := json.Marshal(req)
	cmd := exec.Command("python3", "-I", "-B", "-S", "-c", engine)
	cmd.Dir, cmd.Stdin, cmd.Env = work, bytes.NewReader(in), []string{"TMPDIR=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	code := 0
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	var rep engineReport
	if err := json.Unmarshal(out, &rep); err != nil {
		t.Fatalf("engine output %q: %v", out, err)
	}
	return rep, code
}

func mutated(rep engineReport) []string {
	var ms []string
	for _, m := range rep.Mutants {
		ms = append(ms, strings.TrimSpace(m.Mutated)+" | "+m.Op+" | "+m.Outcome)
	}
	return ms
}

func TestEngineOperators(t *testing.T) {
	src := "def f(a, b, xs):\n" +
		"    s = \"a == b\"  # a < b\n" + // 2: only real tokens change
		"    if a < b and not xs:\n" + // 3
		"        return a + 1\n" + // 4
		"    return True if a >= 0 else False\n" + // 5
		"    x = '''a\n" + // 6: inside a multi-line string
		"== b'''\n" + // 7
		"    y = é = 0 if a else 2\n" + // 8: non-ASCII before a conditional expression
		"def g(*args): return a not in args\n" // 9: "/args" would not parse
	pass := []map[string]string{{"name": "ok", "run": "true"}}
	rep, code := runEngine(t, map[string]string{"m.py": src}, map[string][]int{"m.py": {2, 3, 4, 5, 6, 7, 8, 9}}, pass, 100)
	if code != 0 || rep.Baseline != "passed" {
		t.Fatalf("exit %d, %+v", code, rep)
	}
	got := strings.Join(mutated(rep), "\n")
	for _, want := range []string{
		`if not a < b and not xs: | negate if | survived`,
		`if a <= b and not xs: | swap < | survived`,
		`if a < b or not xs: | swap and | survived`,
		`if a < b and xs: | drop not | survived`,
		`return a - 1 | swap + | survived`,
		`return a + 0 | change 1 | survived`,
		`return None | return None | survived`,
		`return True if a > 0 else False | swap >= | survived`,
		`return False if a >= 0 else False | swap True | survived`,
		`return True | keep the if-branch | survived`,
		`return False | keep the else-branch | survived`,
		`y = é = 0 | keep the if-branch | survived`,
		`y = é = 2 | keep the else-branch | survived`,
		`y = é = 1 if a else 2 | change 0 | survived`,
		`def g(*args): return a in args | drop not | survived`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no mutant %q in\n%s", want, got)
		}
	}
	for _, m := range rep.Mutants {
		if m.Line == 2 || m.Line == 6 || m.Line == 7 {
			t.Errorf("mutated a string or comment: %+v", m)
		}
		if strings.Contains(m.Mutated, "/args") {
			t.Errorf("a mutant that does not parse: %+v", m)
		}
		if m.Path != "m.py" || m.Original == m.Mutated {
			t.Errorf("bad mutant %+v", m)
		}
	}
	n := 0 // "return None" and "keep the else-branch" give the same line 5 once
	for _, m := range rep.Mutants {
		if m.Line == 5 && strings.TrimSpace(m.Mutated) == "return None" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d copies of one mutant", n)
	}
}

func TestEngineOutcomes(t *testing.T) {
	files := map[string]string{
		"pages.py": "def next_token(page):\n    return page[-1] if page else None\n",
		"lib/d.py": "",
	}
	checks := []map[string]string{
		{"name": "visible", "run": "python3 -B -c 'from pages import next_token; assert next_token([4, 9]) == 9'"},
		{"name": "empty", "run": "python3 -B -c 'from pages import next_token; assert next_token([]) is None'"},
	}
	rep, code := runEngine(t, files, map[string][]int{"pages.py": {2}}, checks, 100)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	want := map[string]string{
		"return page[+1] if page else None":     "survived",
		"return page[-1]":                       "killed empty",
		"return None":                           "killed visible",
		"return page[-0] if page else None":     "killed visible",
		"return page[-1] if not page else None": "killed visible",
	}
	if len(rep.Mutants) != len(want) {
		t.Fatalf("mutants %v", mutated(rep))
	}
	for _, m := range rep.Mutants {
		got := m.Outcome
		if m.KilledBy != "" {
			got += " " + m.KilledBy
		}
		if want[strings.TrimSpace(m.Mutated)] != got {
			t.Errorf("%q: %s, want %s", m.Mutated, got, want[strings.TrimSpace(m.Mutated)])
		}
	}

	// Each mutant starts from the commit as it is: a mutant in a.py is gone when b.py's runs.
	two := map[string]string{"a.py": "x = 1\n", "b.py": "y = 1\n"}
	either := []map[string]string{{"name": "either", "run": "python3 -B -c 'import a, b; assert a.x == 1 or b.y == 1'"}}
	rep, _ = runEngine(t, two, map[string][]int{"a.py": {1}, "b.py": {1}}, either, 100)
	if len(rep.Mutants) != 2 || rep.Mutants[0].Outcome != "survived" || rep.Mutants[1].Outcome != "survived" {
		t.Errorf("mutants leak into each other: %+v", rep.Mutants)
	}

	rep, _ = runEngine(t, files, map[string][]int{"pages.py": {2}}, checks, 2)
	if len(rep.Mutants) != 2 || !rep.Truncated {
		t.Errorf("limit: %d mutants, truncated %v", len(rep.Mutants), rep.Truncated)
	}
	slow := []map[string]string{{"name": "slow", "run": "python3 -B -c 'from pages import next_token; import time; assert next_token([4, 9]) == 9 or time.sleep(30)'"}}
	start := time.Now()
	rep, _ = runEngine(t, files, map[string][]int{"pages.py": {2}}, slow, 100)
	for _, m := range rep.Mutants {
		switch strings.TrimSpace(m.Mutated) {
		case "return page[-1]", "return page[+1] if page else None":
			if m.Outcome != "survived" {
				t.Errorf("should survive: %+v", m)
			}
		default:
			if m.Outcome != "killed" || m.How != "timeout" || m.KilledBy != "slow" {
				t.Errorf("a timeout is a kill: %+v", m)
			}
		}
	}
	if time.Since(start) > 20*time.Second {
		t.Error("the timeout did not stop the check")
	}
	rep, _ = runEngine(t, files, map[string][]int{"pages.py": {2}}, []map[string]string{{"name": "broken", "run": "false"}}, 100)
	if rep.Baseline != "failed" || rep.BaselineCheck != "broken" || len(rep.Mutants) != 0 {
		t.Errorf("baseline: %+v", rep)
	}
	for name, f := range map[string]map[string]string{"unsafe path": {"../x.py": ""}, "absolute": {"/x.py": ""}} {
		if rep, code := runEngine(t, f, map[string][]int{}, checks, 1); code != 3 || rep.Error == "" {
			t.Errorf("%s: exit %d %+v", name, code, rep)
		}
	}
	if rep, code := runEngine(t, files, map[string][]int{"other.py": {1}}, checks, 1); code != 3 || rep.Error == "" {
		t.Errorf("target outside the tree: exit %d %+v", code, rep)
	}
	if rep, code := runEngine(t, map[string]string{"bad.py": "def (:\n"}, map[string][]int{"bad.py": {1}}, checks, 1); code != 3 || rep.Error == "" {
		t.Errorf("unparsable file: exit %d %+v", code, rep)
	}
}

func testKeys(t *testing.T) receipt.Keys {
	t.Helper()
	d := t.TempDir()
	ec, err := receipt.LoadOrCreateKey(filepath.Join(d, "k.pem"))
	if err != nil {
		t.Fatal(err)
	}
	pq, err := receipt.LoadOrCreatePQKey(filepath.Join(d, "pq.pem"))
	if err != nil {
		t.Fatal(err)
	}
	return receipt.Keys{EC: ec, PQ: pq}
}

var (
	subj = binding.Subject{Format: binding.Format, RepoID: "123456", PR: 7, Head: strings.Repeat("a", 40),
		GitTree: strings.Repeat("b", 40), FilesSHA256: strings.Repeat("c", 64), ReviewID: strings.Repeat("d", 32)}
	baseID = strings.Repeat("e", 40)
	pol    = []byte(`{"version": 1, "workdir": "/workspace", "checks": [{"name": "t", "run": "true"}]}`)
)

func statement() Statement {
	d := Diff{Targets: map[string][]int{"pages.py": {2}}, Removed: map[string][]string{"pages.py": {"    return page[-1]"}}}
	rep := engineReport{Mutants: []Mutant{
		{Path: "pages.py", Line: 2, Op: "keep the if-branch", Original: "    return page[-1] if page else None", Mutated: "    return page[-1]", Outcome: "survived"},
		{Path: "pages.py", Line: 2, Op: "return None", Original: "    return page[-1] if page else None", Mutated: "    return None", Outcome: "killed", KilledBy: "t", How: "exit 1"},
	}}
	return Build(subj, baseID, pol, "python@sha256:"+strings.Repeat("f", 64), d, rep, time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
}

func TestBuildAndText(t *testing.T) {
	st := statement()
	if st.Killed != 1 || st.Survived != 1 || st.Score() != 0.5 || !st.Mutants[0].Reverts || st.Mutants[1].Reverts {
		t.Fatalf("%+v", st)
	}
	txt := st.Text()
	for _, want := range []string{"caught 1 of 2 bugs", "50%", "!! Every approved check passes with this change undone at pages.py:2",
		"SURVIVED  pages.py:2", "this is the line before the change", "caught    pages.py:2     return None"} {
		if !strings.Contains(txt, want) {
			t.Errorf("no %q in\n%s", want, txt)
		}
	}
	if strings.Index(txt, "SURVIVED") > strings.Index(txt, "caught    ") {
		t.Error("survivors should come first")
	}
	st.Mutants[0].Mutated = "\x1b]0;pwned\x07return 1"
	if strings.Contains(st.Text(), "\x1b") || strings.Contains(st.Text(), "\x07") {
		t.Error("control characters reach the terminal")
	}
	if (Statement{}).Score() != 0 || !strings.Contains((Statement{}).Text(), "No mutants") {
		t.Error("empty statement")
	}
}

func TestSignVerify(t *testing.T) {
	k := testKeys(t)
	pub := k.Public()
	sign := func(st Statement) []byte {
		env, err := Sign(st, k)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(env)
		return b
	}
	good := sign(statement())
	st, err := Verify(good, pub, subj, baseID, pol)
	if err != nil || st.Killed != 1 || !st.Mutants[0].Reverts {
		t.Fatalf("%v %+v", err, st)
	}
	other := subj
	other.Head = strings.Repeat("9", 40)
	newReview := subj
	newReview.ReviewID = strings.Repeat("8", 32)
	lying := statement()
	lying.Killed, lying.Survived = 2, 0
	legacy := statement()
	legacy.SigAlgs = legacy.SigAlgs[:1]
	tampered := bytes.Replace(good, []byte(`"payload":"ey`), []byte(`"payload":"ez`), 1)
	otherKeys := testKeys(t).Public()
	rec, _ := receipt.Sign(receipt.Receipt{}, k)
	recB, _ := json.Marshal(rec)
	for name, c := range map[string]struct {
		proof   []byte
		pub     receipt.PublicKeys
		subject binding.Subject
		base    string
		policy  []byte
		want    error
	}{
		"other head":     {good, pub, other, baseID, pol, ErrMismatch},
		"new review ID":  {good, pub, newReview, baseID, pol, ErrMismatch},
		"other base":     {good, pub, subj, strings.Repeat("7", 40), pol, ErrMismatch},
		"other policy":   {good, pub, subj, baseID, append(pol, ' '), ErrMismatch},
		"tampered":       {tampered, pub, subj, baseID, pol, ErrSignature},
		"other signer":   {good, otherKeys, subj, baseID, pol, ErrSignature},
		"ECDSA only key": {good, receipt.PublicKeys{EC: pub.EC}, subj, baseID, pol, ErrSignature},
		"a receipt":      {recB, pub, subj, baseID, pol, ErrSignature},
		"lying counts":   {sign(lying), pub, subj, baseID, pol, nil},
		"one algorithm":  {sign(legacy), pub, subj, baseID, pol, nil},
		"trailing data":  {append(append([]byte{}, good...), "{}"...), pub, subj, baseID, pol, nil},
		"oversized":      {append(append([]byte{}, good...), bytes.Repeat([]byte(" "), MaxProof)...), pub, subj, baseID, pol, nil},
	} {
		_, err := Verify(c.proof, c.pub, c.subject, c.base, c.policy)
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) || (c.want == nil && (errors.Is(err, ErrMismatch) || errors.Is(err, ErrSignature))) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if _, err := receipt.SignPayload(receipt.PayloadType, []byte("{}"), k); err == nil {
		t.Error("SignPayload signed a receipt type")
	}
	if _, err := receipt.SignPayload(PayloadType, []byte("{}"), receipt.Keys{EC: k.EC}); err == nil {
		t.Error("SignPayload signed without ML-DSA")
	}
}

// #45 review: Git ends a "---"/"+++" path that has a space with a tab. Such a file is still
// a target next to an ordinary one.
func TestParseDiffPathWithSpace(t *testing.T) {
	d, err := parseDiff("diff --git a/my file.py b/my file.py\n--- a/my file.py\t\n+++ b/my file.py\t\n@@ -1 +1 @@\n-x = 1\n+x = 2\n" +
		"diff --git a/other.py b/other.py\n--- a/other.py\n+++ b/other.py\n@@ -3 +3 @@\n-y = 1\n+y = 2\n")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(d.Targets) != "map[my file.py:[1] other.py:[3]]" {
		t.Fatalf("targets %v", d.Targets)
	}
}

// #45 review: the mutant budget applies while mutants are made: with max_mutants 2 the
// engine makes 3 (the third only says the plan was cut), however many lines changed.
func TestEnginePlanStopsAtBudget(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	src := strings.Repeat("x = 1 + 2 == 3\n", 200)
	lines := make([]int, 200)
	for i := range lines {
		lines[i] = i + 1
	}
	tl, _ := json.Marshal(lines)
	probe := strings.TrimSuffix(engine, "\nif __name__ == \"__main__\":\n    main()\n") + `
made = [0]
inner = mutants_for
def mutants_for(*a):
    for m in inner(*a):
        made[0] += 1
        yield m
plan, truncated = plan_for({"m.py": ` + string(tl) + `}, {"m.py": ` + fmt.Sprintf("%q", src) + `.encode()}, 2)
assert len(plan) == 2 and truncated and made[0] == 3, (len(plan), truncated, made[0])
assert all("_source" not in m for m in plan)
print("ok")
`
	if probe == engine {
		t.Fatal("engine no longer ends with the main guard")
	}
	out, err := exec.Command("python3", "-I", "-B", "-S", "-c", probe).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("%v: %s", err, out)
	}
}
