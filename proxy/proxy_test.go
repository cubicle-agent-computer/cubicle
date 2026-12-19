package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAllowed(t *testing.T) {
	p := Policy{Allow: []string{"pypi.org", "*.github.com", "Echo.Test:8443"}}
	cases := []struct {
		host string
		port int
		want bool
	}{
		{"pypi.org", 443, true}, {"pypi.org", 80, true}, {"PYPI.org.", 443, true},
		{"pypi.org", 22, false}, {"files.pypi.org", 443, false},
		{"api.github.com", 443, true}, {"github.com", 443, false}, {"evilgithub.com", 443, false},
		{"echo.test", 8443, true}, {"echo.test", 443, false},
	}
	for _, c := range cases {
		if got := p.allowed(c.host, c.port); got != c.want {
			t.Errorf("allowed(%s:%d) = %v, want %v", c.host, c.port, got, c.want)
		}
	}
}

func TestForbidden(t *testing.T) {
	for _, s := range []string{"10.96.0.1", "172.18.0.2", "192.168.1.1", "127.0.0.1", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "::1", "fd00:ec2::254", "::ffff:10.0.0.1", "fe80::1"} {
		if !forbidden(netip.MustParseAddr(s)) {
			t.Errorf("%s should be forbidden", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "151.101.0.223", "2606:4700::1111"} {
		if forbidden(netip.MustParseAddr(s)) {
			t.Errorf("%s should be allowed", s)
		}
	}
}

// harness: a proxy whose resolver maps every name to 127.0.0.1, and "fixture" names
// are marked private-OK so tests can reach local upstreams.
func harness(t *testing.T, fixtures ...string) (*State, *httptest.Server) {
	st := NewState(fixtures, nil)
	st.resolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return nil, fmt.Errorf("no dns in tests")
	}}
	px := httptest.NewServer(st)
	t.Cleanup(px.Close)
	return st, px
}

func client(px *httptest.Server) *http.Client {
	u, _ := url.Parse(px.URL)
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 5 * time.Second}
}

func TestDenyByDefault(t *testing.T) {
	st, px := harness(t)
	resp, err := client(px).Get("http://1.1.1.1/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("unregistered source: status %d, want 403", resp.StatusCode)
	}
	if evs := st.Events("unregistered", 0); len(evs) != 1 || evs[0].Decision != "blocked" {
		t.Fatalf("want 1 blocked event, got %+v", evs)
	}
}

func TestPolicyAndPrivate(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") }))
	defer up.Close()
	upPort := up.Listener.Addr().(*net.TCPAddr).Port
	st, px := harness(t)
	st.Register("127.0.0.1", Policy{Sandbox: "sbx-1", Allow: []string{fmt.Sprintf("127.0.0.1:%d", upPort)}})
	c := client(px)
	get := func(u string) int {
		resp, err := c.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	// On the allowlist, but loopback: private addresses are refused whatever the policy says.
	if code := get(up.URL); code != 403 {
		t.Fatalf("allowlisted loopback: %d, want 403", code)
	}
	if code := get("http://169.254.169.254/latest/meta-data/"); code != 403 {
		t.Fatalf("metadata: %d, want 403", code)
	}
	if code := get("http://1.1.1.1/"); code != 403 {
		t.Fatalf("not allowlisted: %d, want 403", code)
	}
	evs := st.Events("sbx-1", 0)
	if len(evs) != 3 || !strings.Contains(evs[0].Reason, "private") || evs[2].Reason != "not on the allowlist" {
		t.Fatalf("events: %+v", evs)
	}
	if got := st.Events("sbx-1", 2); len(got) != 1 || got[0].Seq != 3 {
		t.Fatalf("after=2: %+v", got)
	}
}

func TestLearnModeAndTunnelAndRevoke(t *testing.T) {
	block := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			w.Write([]byte("."))
			w.(http.Flusher).Flush()
			<-block
		}
		io.WriteString(w, "hello")
	}))
	defer up.Close()
	defer close(block)
	port := up.Listener.Addr().(*net.TCPAddr).Port
	st, px := harness(t, "127.0.0.1")
	st.Register("127.0.0.1", Policy{Sandbox: "sbx-2", Mode: "learn"})

	// Learn mode: not allowlisted, so it's let through but marked "learned".
	resp, err := client(px).Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "hello" {
		t.Fatalf("learn mode body %q", b)
	}
	// CONNECT tunnel, held open, then revoked.
	conn, err := net.Dial("tcp", px.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "CONNECT 127.0.0.1:%d HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n", port, port)
	br := bufio.NewReader(conn)
	line, _ := br.ReadString('\n')
	if !strings.Contains(line, "200") {
		t.Fatalf("CONNECT: %q", line)
	}
	br.ReadString('\n')
	fmt.Fprintf(conn, "GET /slow HTTP/1.1\r\nHost: x\r\n\r\n")
	for { // read until the first body byte arrives, so the tunnel is live
		l, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if l == "\r\n" {
			break
		}
	}
	if n, ok := st.Revoke("127.0.0.1"); !ok || n != 2 {
		t.Fatalf("revoke closed %d (found %v), want 2 (client+upstream)", n, ok)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadAll(br); err != nil {
		t.Fatalf("tunnel not cut by revoke: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var evs []Event
	for time.Now().Before(deadline) {
		if evs = st.Events("sbx-2", 0); len(evs) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(evs) != 2 || evs[0].Decision != "learned" || evs[1].TLS != "tunnel; not TLS" || evs[1].Reason != "revoked" {
		t.Fatalf("events: %+v", evs)
	}
	// After revoke the source is unregistered again.
	resp, err = client(px).Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("after revoke: %d, want 403", resp.StatusCode)
	}
}

func TestTunnelRecordsServerKX(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hi") }))
	defer up.Close()
	port := up.Listener.Addr().(*net.TCPAddr).Port
	st, px := harness(t, "127.0.0.1")
	st.Register("127.0.0.1", Policy{Sandbox: "sbx-kx", Allow: []string{fmt.Sprintf("127.0.0.1:%d", port)}})
	for _, tc := range []struct {
		curves []tls.CurveID
		max    uint16
		want   string
	}{
		{nil, 0, "tunnel; TLS1.3 X25519MLKEM768"},
		{[]tls.CurveID{tls.X25519}, 0, "tunnel; TLS1.3 X25519"},
		{nil, tls.VersionTLS12, "tunnel; TLS1.2"},
	} {
		c := client(px)
		c.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true, CurvePreferences: tc.curves, MaxVersion: tc.max}
		resp, err := c.Get(up.URL)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		c.CloseIdleConnections()
		var got string
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if evs := st.Events("sbx-kx", 0); len(evs) > 0 {
				got = evs[len(evs)-1].TLS
				if got == tc.want {
					break
				}
			}
		}
		if got != tc.want {
			t.Errorf("want %q, got %q", tc.want, got)
		}
	}
}

func TestAdminAuth(t *testing.T) {
	st, _ := harness(t)
	h := adminRoutes(st, "0123456789abcdef")
	req := httptest.NewRequest("PUT", "/v1/sandboxes/10.0.0.5", strings.NewReader(`{"sandbox":"s"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("no token: %d", rec.Code)
	}
	req = httptest.NewRequest("PUT", "/v1/sandboxes/10.0.0.5", strings.NewReader(`{"sandbox":"s","mode":"open"}`))
	req.Header.Set("Authorization", "Bearer 0123456789abcdef")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("bad mode: %d", rec.Code)
	}
	req = httptest.NewRequest("PUT", "/v1/sandboxes/10.0.0.5", strings.NewReader(`{"sandbox":"s"}`))
	req.Header.Set("Authorization", "Bearer 0123456789abcdef")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 204 || rec.Header().Get("X-Cubicle-Boot") != bootID {
		t.Fatalf("registration: %d, boot %q", rec.Code, rec.Header().Get("X-Cubicle-Boot"))
	}
}

// Review finding 7: dropped events leave a gap in Seq, and each events response names
// the proxy run its numbers belong to.
func TestEventsDropOldestAndNameTheBoot(t *testing.T) {
	st := NewState(nil, nil)
	for i := 0; i < maxEvents+2; i++ {
		st.emit(Event{Sandbox: "s", Host: "h"})
	}
	evs := st.Events("s", 0)
	if len(evs) != maxEvents || evs[0].Seq != 3 || evs[len(evs)-1].Seq != maxEvents+2 {
		t.Fatalf("kept %d, first %d", len(evs), evs[0].Seq)
	}
	srv := httptest.NewServer(adminRoutes(st, "0123456789abcdef"))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/v1/events?sandbox=s&after=10001", nil)
	req.Header.Set("Authorization", "Bearer 0123456789abcdef")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("X-Cubicle-Boot") != bootID || bootID == "" {
		t.Fatalf("boot header %q", resp.Header.Get("X-Cubicle-Boot"))
	}
}
