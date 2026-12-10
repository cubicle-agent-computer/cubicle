package export

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
)

func TestRedactLeaksNothing(t *testing.T) {
	code := 0
	secretish := []string{"acme-internal", "customers.py", "db.acme.corp", "SELECT", "hunter2", "/srv/acme"}
	evs := []audit.Event{
		{Type: "session_start", Mode: "enforce", Allow: []string{"db.acme.corp"}, Secrets: []string{"DB_PASS@db.acme.corp"}},
		{Type: "exec", Command: "python3 /srv/acme/customers.py --query 'SELECT * FROM acme-internal' --pw hunter2", ExitCode: &code, StdoutBytes: 10},
		{Type: "exec", Command: "/opt/acme-internal/tool", ExitCode: &code},
		{Type: "file", Path: "/srv/acme/customers.py", Change: "modified"},
		{Type: "network", Host: "db.acme.corp", Port: 5432, Decision: "blocked", Reason: "not on the allowlist"},
		{Type: "network", Host: "db.acme.corp", Port: 443, Decision: "allowed", Secrets: []string{"DB_PASS"}},
	}
	x := Redact(evs, []byte("customer-key"))
	b, _ := json.Marshal(x)
	for _, s := range secretish {
		if strings.Contains(string(b), s) {
			t.Errorf("export leaks %q: %s", s, b)
		}
	}
	if x.Events[1].Program != "python3" || x.Events[2].Program != "other" || x.Events[3].Ext != ".py" {
		t.Errorf("metadata: %+v", x.Events[1:4])
	}
	if x.Events[4].Ref != x.Events[5].Ref || x.Events[5].Secrets != 1 {
		t.Errorf("same host should give the same ref: %+v", x.Events[4:])
	}
	if y := Redact(evs, []byte("other-key")); y.Events[3].Ref == x.Events[3].Ref {
		t.Error("refs must depend on the customer's key")
	}
	if len(x.Reasons) == 0 || x.Reasons[0] != "no_checks" {
		t.Errorf("reasons should be categories: %v", x.Reasons)
	}
}
