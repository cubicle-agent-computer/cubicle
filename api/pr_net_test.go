package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPRClosedSession(t *testing.T) {
	s, do := testServer(t, &fake{})
	id := create(t, do)
	p := &fakeProxy{}
	s.egress = p.start(t)
	p.set("b1")
	if c, _ := do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`); c != 200 {
		t.Fatal(c)
	}
	if c, _ := do("DELETE", "/sandboxes/"+id, ""); c != 204 {
		t.Fatal(c)
	}
	before := receiptOf(t, do, id)
	p.set("b2")
	after := receiptOf(t, do, id)
	if before.Verdict != after.Verdict {
		t.Errorf("proxy restarted after destroy: %s -> %s, %v", before.Verdict, after.Verdict, after.Incomplete)
	}
}
func TestPRUnavailableProxy(t *testing.T) {
	s, do := testServer(t, &fake{})
	id := create(t, do)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer proxy.Close()
	s.egress = &Egress{URL: proxy.URL}
	c, _ := do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`)
	r := receiptOf(t, do, id)
	if r.Verdict == "VERIFIED" {
		t.Errorf("proxy events HTTP 503, exec HTTP %d, next receipt %s, incomplete %v", c, r.Verdict, r.Incomplete)
	}
}
