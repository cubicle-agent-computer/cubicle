package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

// fakeProxy serves /v1/events from a list it can change, like the proxy after trimming or
// a restart. boot "" leaves the header out (a proxy older than the header).
type fakeProxy struct {
	mu   sync.Mutex
	boot string
	seqs []int
	gets []int // the after= of each request
}

func (p *fakeProxy) set(boot string, seqs ...int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.boot, p.seqs = boot, seqs
}

func (p *fakeProxy) start(t *testing.T) *Egress {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		p.gets = append(p.gets, after)
		if p.boot != "" {
			w.Header().Set("X-Cubicle-Boot", p.boot)
		}
		out := []netEvent{}
		for _, s := range p.seqs {
			if s > after {
				out = append(out, netEvent{Seq: s, Host: fmt.Sprint("h", s), Port: 443, Decision: "allowed"})
			}
		}
		json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return &Egress{URL: srv.URL, Token: "t"}
}

func TestEventsGaps(t *testing.T) {
	ctx := context.Background()
	p := &fakeProxy{}
	e := p.start(t)
	cases := []struct {
		name     string
		boot     string
		seqs     []int
		cur      NetCursor
		wantSeqs int
		wantCur  NetCursor
		wantGap  string
	}{
		{"contiguous", "b1", []int{1, 2}, NetCursor{}, 2, NetCursor{2, "b1"}, ""},
		{"oldest dropped", "b1", []int{3, 4}, NetCursor{}, 2, NetCursor{4, "b1"}, "2 connection event(s) were dropped"},
		{"dropped after the cursor", "b1", []int{1, 2, 5}, NetCursor{2, "b1"}, 1, NetCursor{5, "b1"}, "2 connection event(s) were dropped"},
		{"nothing new", "b1", []int{1, 2}, NetCursor{2, "b1"}, 0, NetCursor{2, "b1"}, ""},
		{"restart", "b2", []int{1, 2}, NetCursor{5, "b1"}, 2, NetCursor{2, "b2"}, "restarted"},
		{"restart, nothing new yet", "b2", nil, NetCursor{5, "b1"}, 0, NetCursor{0, "b2"}, "restarted"},
		{"older proxy, no boot", "", []int{1, 2}, NetCursor{}, 2, NetCursor{2, ""}, ""},
		{"older proxy, dropped", "", []int{2}, NetCursor{}, 1, NetCursor{2, ""}, "1 connection event(s) were dropped"},
	}
	for _, c := range cases {
		p.set(c.boot, c.seqs...)
		evs, cur, gaps, err := e.Events(ctx, "s", c.cur)
		if err != nil || len(evs) != c.wantSeqs || cur != c.wantCur {
			t.Errorf("%s: %v, %d events, cursor %+v (want %d, %+v)", c.name, err, len(evs), cur, c.wantSeqs, c.wantCur)
		}
		if got := strings.Join(gaps, "|"); (c.wantGap == "") != (got == "") || !strings.Contains(got, c.wantGap) {
			t.Errorf("%s: gaps %q, want %q", c.name, got, c.wantGap)
		}
	}
}

// End to end through the handlers: a gap reaches the receipt, and a pull whose events can't
// be written leaves the cursor where it was, so nothing is skipped.
func TestNetworkGapReachesReceipt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	p := &fakeProxy{}
	s, do := testServer(t, &fake{})
	id := create(t, do)
	s.egress = p.start(t)

	p.set("b1", 2, 3) // event 1 was dropped
	os.Chmod(s.rec.Path(id), 0o444)
	code, _ := do("GET", "/sandboxes/"+id+"/receipt", "") // pulls network events first
	os.Chmod(s.rec.Path(id), 0o644)
	if code != http.StatusInternalServerError || s.netCur[id] != (NetCursor{}) {
		t.Fatalf("unwritable log: %d, cursor %+v", code, s.netCur[id])
	}
	r := receiptOf(t, do, id)
	hosts := 0
	for _, e := range events(t, s, id) {
		if e.Type == "network" {
			hosts++
		}
	}
	if hosts != 2 || r.Verdict == receipt.Verified || !strings.Contains(strings.Join(r.Incomplete, "|"), "1 connection event(s) were dropped") {
		t.Fatalf("%d network events, %s, %v", hosts, r.Verdict, r.Incomplete)
	}
	// A restart is caught by the pull itself, before the watcher notices.
	p.set("b2", 1)
	r = receiptOf(t, do, id)
	if !strings.Contains(strings.Join(r.Incomplete, "|"), "restarted") || s.netCur[id] != (NetCursor{1, "b2"}) {
		t.Fatalf("after restart: %v, cursor %+v", r.Incomplete, s.netCur[id])
	}
}
