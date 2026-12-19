package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fill sets every string in v (at any depth, in slices and behind pointers) to a sentinel, so
// a field added later is covered without editing this test.
func fill(v reflect.Value, n *int) {
	switch v.Kind() {
	case reflect.String:
		*n++
		v.SetString(fmt.Sprintf("SENTINEL%d-acme-internal.example/secret?token=x stderr: provider reply", *n))
	case reflect.Ptr:
		if v.IsNil() && v.Type().Elem() != reflect.TypeOf(time.Time{}) {
			v.Set(reflect.New(v.Type().Elem()))
		}
		if !v.IsNil() {
			fill(v.Elem(), n)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).CanSet() {
				fill(v.Field(i), n)
			}
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		for i := 0; i < 2; i++ {
			fill(v.Index(i), n)
		}
	}
}

func sentinelReport(t *testing.T) Report {
	var r Report
	n := 0
	fill(reflect.ValueOf(&r).Elem(), &n)
	if n < 30 {
		t.Fatalf("only %d string fields filled", n)
	}
	r.Example, r.Decision, r.Reason, r.Signature, r.Revision, r.Checks = true, "FAIL", "CHECK_FAILED", SigValid, RevSame, ChecksFailed
	r.CheckList[0].ExitCode = 1
	return r
}

func TestPublicDropsEverySentinel(t *testing.T) {
	v, err := Public(sentinelReport(t))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := PublicHTML(&b, []PublicView{v}); err != nil {
		t.Fatal(err)
	}
	page := b.String()
	for _, s := range []string{"SENTINEL", "acme", "token", "stderr", "provider"} {
		if strings.Contains(page, s) {
			t.Fatalf("public page contains %q", s)
		}
	}
	if v.Failed != 1 || v.Passed != 1 || v.Rows[0] != (PublicCheck{"Check 1", "failed"}) {
		t.Fatalf("counts: %+v", v)
	}
	if !strings.Contains(page, `<span class="example">Synthetic example</span>`) || !strings.Contains(page, "<title>Cubicle review report (synthetic example)</title>") {
		t.Fatal("no visible synthetic-example label")
	}
	noNetwork(t, "public", page)
}

func TestPublicRefusesOutsideTheAllowlist(t *testing.T) {
	ok := sentinelReport(t)
	for name, change := range map[string]func(*Report){
		"not an example":   func(r *Report) { r.Example = false },
		"unknown reason":   func(r *Report) { r.Reason = "<b>free text</b>" },
		"unknown decision": func(r *Report) { r.Decision = "HOLD" },
		"unknown enum":     func(r *Report) { r.Checks = "great" },
		"superseded":       func(r *Report) { r.Decision = "SUPERSEDED" },
	} {
		r := ok
		change(&r)
		if _, err := Public(r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDemoIsThePackagedExamples(t *testing.T) {
	views, err := Demo()
	if err != nil {
		t.Fatal(err)
	}
	ins := states(t)
	var a, b bytes.Buffer
	PublicHTML(&a, views)
	PublicHTML(&b, views)
	if a.String() != b.String() || len(views) != len(DemoStates) {
		t.Fatal("the public page is not reproducible")
	}
	for i, name := range DemoStates {
		r := Build(ins[name])
		if views[i].Decision != r.Decision || views[i].Reason != r.Reason || views[i].Checks != r.Checks {
			t.Errorf("%s: public %s %s, built %s %s", name, views[i].Decision, views[i].Reason, r.Decision, r.Reason)
		}
	}
	for i, name := range DemoStates {
		if v := views[i]; (name == "unknown-evidence" || name == "invalid-signature") && (v.Rows != nil || v.Passed+v.Failed != 0) {
			t.Errorf("%s: public rows for results the decision doesn't vouch for: %+v", name, v)
		}
	}
	page := a.String()
	for _, s := range []string{"aaaaaaaa", "bbbbbbbb", "dddddddd", "123456", "rev-1", "python3", "visible", "pages"} {
		if strings.Contains(page, s) {
			t.Errorf("public page contains %q from the examples", s)
		}
	}
	// the packaged JSON stays strictly in the v1 schema
	for _, name := range DemoStates {
		raw, _ := examples.ReadFile("examples/" + name + ".json")
		var m map[string]any
		json.Unmarshal(raw, &m)
		if m["schema"] != Schema || m["example"] != true {
			t.Errorf("%s: schema %v example %v", name, m["schema"], m["example"])
		}
	}
}
