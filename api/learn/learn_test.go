package learn

import (
	"reflect"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
)

func net(host string, port int, decision, reason string) audit.Event {
	return audit.Event{Type: "network", Host: host, Port: port, Decision: decision, Reason: reason, BytesDown: 10}
}

func TestPropose(t *testing.T) {
	a := []audit.Event{
		{Type: "exec", Command: "pip install requests"},
		net("pypi.org", 443, "learned", ""),
		net("files.pythonhosted.org", 443, "learned", ""),
		net("pypi.org", 443, "learned", ""),
		net("169.254.169.254", 80, "blocked", "private or reserved address 169.254.169.254"),
	}
	b := []audit.Event{
		net("pypi.org", 443, "allowed", ""),
		net("db.internal", 5432, "blocked", "not on the allowlist"),
	}
	p := Propose(a, b)
	want := []string{"db.internal:5432", "files.pythonhosted.org", "pypi.org"}
	if !reflect.DeepEqual(p.Allow, want) {
		t.Fatalf("allow = %v, want %v", p.Allow, want)
	}
	if p.Sessions != 2 || len(p.Refused) != 1 || p.Refused[0].Host != "169.254.169.254" {
		t.Fatalf("proposal: %+v", p)
	}
	for _, h := range p.Hosts {
		if h.Host == "pypi.org" && (h.Attempts != 3 || h.Sessions != 2 || h.Seen != "learned" || h.Bytes != 30) {
			t.Fatalf("pypi.org: %+v", h)
		}
	}
}
