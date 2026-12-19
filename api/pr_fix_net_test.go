package main

// Coverage for the PR #42 review fixes beyond the reproductions in pr_net_test.go: outage
// recovery, closed sessions, and concurrent reads.

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

// switchable fronts a fakeProxy and answers 503 while down.
func switchable(t *testing.T, p *fakeProxy) (*Egress, *atomic.Bool) {
	inner := p.start(t)
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		resp, err := http.Get(inner.URL + r.URL.RequestURI())
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if b := resp.Header.Get("X-Cubicle-Boot"); b != "" {
			w.Header().Set("X-Cubicle-Boot", b)
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return &Egress{URL: srv.URL, Token: "t"}, &down
}

// #42: an outage keeps receipts unverified; the first read that works catches up from the
// kept cursor, once.
func TestPRProxyRecovery(t *testing.T) {
	s, do := testServer(t, &fake{})
	id := create(t, do)
	p := &fakeProxy{}
	var down *atomic.Bool
	s.egress, down = switchable(t, p)
	p.set("b1", 1)
	do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`)
	if r := receiptOf(t, do, id); r.Verdict != receipt.Verified {
		t.Fatalf("proxy up: %s %v", r.Verdict, r.Reasons)
	}
	down.Store(true)
	p.set("b1", 1, 2, 3)
	if c, _ := do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`); c != 200 {
		t.Fatal(c)
	}
	for i := 0; i < 2; i++ {
		if r := receiptOf(t, do, id); r.Verdict == receipt.Verified || len(r.Incomplete) != 1 {
			t.Fatalf("proxy down: %s %v", r.Verdict, r.Incomplete)
		}
	}
	if n := count(events(t, s, id), "network"); n != 1 || s.netCur[id] != (NetCursor{1, "b1"}) {
		t.Fatalf("during the outage: %d network events, cursor %+v", n, s.netCur[id])
	}
	down.Store(false)
	for i := 0; i < 2; i++ {
		if r := receiptOf(t, do, id); r.Verdict != receipt.Verified {
			t.Fatalf("after recovery: %s %v", r.Verdict, r.Reasons)
		}
	}
	var hosts []string
	evs := events(t, s, id)
	for _, e := range evs {
		if e.Type == "network" {
			hosts = append(hosts, e.Host)
		}
	}
	if strings.Join(hosts, ",") != "h1,h2,h3" || count(evs, "incomplete") != 0 {
		t.Fatalf("caught up: %v, %d incomplete", hosts, count(evs, "incomplete"))
	}
}

// #42: a closed session's record is final: later proxy restarts or outages don't touch it,
// a live session still sees a restart, and a final drain that can't read the proxy is noted.
func TestPRClosedSessionFinal(t *testing.T) {
	t.Run("live restart", func(t *testing.T) {
		s, do := testServer(t, &fake{})
		id := create(t, do)
		p := &fakeProxy{}
		s.egress = p.start(t)
		p.set("b1", 1)
		do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`)
		p.set("b2")
		if r := receiptOf(t, do, id); r.Verdict == receipt.Verified || len(r.Incomplete) != 1 || !strings.Contains(r.Incomplete[0], "restarted") {
			t.Fatalf("live restart: %s %v", r.Verdict, r.Incomplete)
		}
	})
	t.Run("closed", func(t *testing.T) {
		s, do := testServer(t, &fake{})
		id := create(t, do)
		p := &fakeProxy{}
		var down *atomic.Bool
		s.egress, down = switchable(t, p)
		p.set("b1", 1)
		do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`)
		if c, _ := do("DELETE", "/sandboxes/"+id, ""); c != 204 {
			t.Fatal(c)
		}
		log1, _ := os.ReadFile(s.rec.Path(id))
		before := receiptOf(t, do, id)
		p.mu.Lock()
		gets := len(p.gets)
		p.mu.Unlock()
		p.set("b2", 1, 2)
		receiptOf(t, do, id)
		down.Store(true)
		after := receiptOf(t, do, id)
		log2, _ := os.ReadFile(s.rec.Path(id))
		p.mu.Lock()
		defer p.mu.Unlock()
		if before.Verdict != receipt.Verified || after.Verdict != before.Verdict || !bytes.Equal(log1, log2) || len(p.gets) != gets {
			t.Fatalf("closed session changed: %s -> %s, log equal %v, %d proxy reads after close", before.Verdict, after.Verdict, bytes.Equal(log1, log2), len(p.gets)-gets)
		}
	})
	t.Run("final drain unread", func(t *testing.T) {
		s, do := testServer(t, &fake{})
		id := create(t, do)
		p := &fakeProxy{}
		var down *atomic.Bool
		s.egress, down = switchable(t, p)
		p.set("b1", 1)
		do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`)
		down.Store(true)
		if c, _ := do("DELETE", "/sandboxes/"+id, ""); c != 204 {
			t.Fatal(c)
		}
		evs := events(t, s, id)
		if n := len(evs); n < 2 || evs[n-2].Type != "incomplete" || evs[n-1].Type != "session_end" {
			t.Fatalf("close without a final drain: %+v", evs)
		}
		down.Store(false)
		if r := receiptOf(t, do, id); r.Verdict == receipt.Verified || len(r.Incomplete) != 1 {
			t.Fatalf("%s %v", r.Verdict, r.Incomplete)
		}
		if len(events(t, s, id)) != len(evs) {
			t.Fatal("closed log changed")
		}
	})
}

// Receipts read while commands run and the session closes: the race detector watches the
// recorder and network state; no network evidence follows session_end and none repeats.
// (An exec already running when destroy starts can still log its own exec event after
// session_end: a separate, older race this test does not cover.)
func TestPRConcurrentReadsAndClose(t *testing.T) {
	s, do := testServer(t, &fake{})
	id := create(t, do)
	p := &fakeProxy{}
	s.egress = p.start(t)
	p.set("b1", 1, 2, 3, 4, 5)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`)
				do("GET", "/sandboxes/"+id+"/receipt?format=bundle", "")
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(5 * time.Millisecond)
		p.set("b2", 1) // a restart while live
		do("DELETE", "/sandboxes/"+id, "")
		p.set("b3", 1, 2)
	}()
	wg.Wait()
	do("GET", "/sandboxes/"+id+"/receipt", "")
	evs := events(t, s, id)
	seen, ended := map[string]bool{}, false
	for _, e := range evs {
		if ended && e.Type != "exec" {
			t.Fatalf("%s event after session_end", e.Type)
		}
		ended = ended || e.Type == "session_end"
		if e.Type == "network" {
			k := e.Host + "@" + e.Time.String()
			if seen[k] {
				t.Fatalf("network event repeated: %s", k)
			}
			seen[k] = true
		}
	}
	if !ended || count(evs, "session_end") != 1 {
		t.Fatal("no single session_end")
	}
}

// #42 review: the cursor is seeded with the proxy run at registration, so a restart before
// the first read is seen even when the new proxy has no events at all.
func TestPRRestartBeforeFirstRead(t *testing.T) {
	s, do := testServer(t, &fake{})
	p := &fakeProxy{}
	s.egress = p.start(t)
	p.set("b1")
	id := create(t, do)
	if s.netCur[id] != (NetCursor{Boot: "b1"}) {
		t.Fatalf("cursor after registration: %+v", s.netCur[id])
	}
	p.set("b2") // restarted: whatever b1 blocked is gone, and b2 has nothing
	if r := receiptOf(t, do, id); r.Verdict == receipt.Verified || len(r.Incomplete) != 1 || !strings.Contains(r.Incomplete[0], "restarted") {
		t.Fatalf("restart before the first read: %s %v", r.Verdict, r.Incomplete)
	}
}
