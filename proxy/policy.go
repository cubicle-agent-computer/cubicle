package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Grant lets a sandbox use one named secret, and only on one host.
type Grant struct {
	Name string `json:"name"`
	Host string `json:"host"`
}

// Policy is what one sandbox may reach. Default is deny.
type Policy struct {
	Sandbox string   `json:"sandbox"`
	Mode    string   `json:"mode"`  // enforce (default) | learn
	Allow   []string `json:"allow"` // "pypi.org", "*.github.com", "host:8443"
	Secrets []Grant  `json:"secrets,omitempty"`
}

// allowed reports whether host:port is on the allowlist. A bare host allows ports 80 and
// 443 only; any other port must be named. "*.x.com" matches subdomains, not x.com itself.
func (p Policy) allowed(host string, port int) bool {
	host = normHost(host)
	for _, a := range p.Allow {
		h, ps, err := net.SplitHostPort(strings.ToLower(a))
		if err != nil {
			h, ps = strings.ToLower(a), ""
		}
		if ps == "" && port != 80 && port != 443 || ps != "" && ps != strconv.Itoa(port) {
			continue
		}
		if h == host || strings.HasPrefix(h, "*.") && strings.HasSuffix(host, h[1:]) {
			return true
		}
	}
	return false
}

func normHost(h string) string { return strings.ToLower(strings.TrimSuffix(h, ".")) }

// Addresses an agent must never reach through the proxy, whatever the allowlist says:
// private ranges (cluster, VPC), loopback, link-local (cloud metadata), CGNAT and reserved.
var forbiddenNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

func forbidden(a netip.Addr) bool {
	a = a.Unmap()
	if a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsMulticast() || a.IsUnspecified() || a.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range forbiddenNets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Event is one connection attempt, recorded when it ends.
type Event struct {
	Seq        int       `json:"seq"`
	Time       time.Time `json:"time"`
	Sandbox    string    `json:"sandbox"`
	SourceIP   string    `json:"source_ip"`
	Method     string    `json:"method"`
	Host       string    `json:"host"`
	Port       int       `json:"port"`
	Decision   string    `json:"decision"` // allowed | learned (learn mode, would be blocked) | blocked
	Reason     string    `json:"reason,omitempty"`
	Status     int       `json:"status,omitempty"`
	BytesUp    int64     `json:"bytes_up"`
	BytesDown  int64     `json:"bytes_down"`
	DurationMs int64     `json:"duration_ms"`
	TLS        string    `json:"tls,omitempty"` // "tunnel; TLS1.3 <group>" (end to end, header read only) or "intercepted; client <g>; upstream <g>"
	Secrets    []string  `json:"secrets,omitempty"`
}

type session struct {
	pol     Policy
	mu      sync.Mutex
	conns   map[io.Closer]struct{}
	revoked bool
}

// track registers live connections so Revoke can cut them. False if already revoked.
func (s *session) track(cs ...io.Closer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked {
		return false
	}
	for _, c := range cs {
		s.conns[c] = struct{}{}
	}
	return true
}

func (s *session) untrack(cs ...io.Closer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range cs {
		delete(s.conns, c)
	}
}

func (s *session) isRevoked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revoked
}

func (s *session) revoke() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revoked = true
	n := len(s.conns)
	for c := range s.conns {
		c.Close()
	}
	s.conns = nil
	return n
}

// maxEvents is how many events the proxy keeps per sandbox. Older ones are dropped; their
// numbers are skipped, so a reader that falls behind sees the gap in Seq.
const maxEvents = 10000

type State struct {
	mu        sync.Mutex
	byIP      map[string]*session
	events    map[string][]Event
	seq       map[string]int
	privateOK map[string]bool // hosts allowed to resolve to private addresses (test fixtures only)
	resolver  *net.Resolver
	log       func(Event)
	mitm      *Interceptor // nil: no secret injection, every CONNECT is a tunnel
}

func NewState(privateOK []string, log func(Event)) *State {
	st := &State{byIP: map[string]*session{}, events: map[string][]Event{}, seq: map[string]int{},
		privateOK: map[string]bool{}, resolver: net.DefaultResolver, log: log}
	for _, h := range privateOK {
		if h = normHost(strings.TrimSpace(h)); h != "" {
			st.privateOK[h] = true
		}
	}
	return st
}

func (st *State) lookup(ip string) *session {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.byIP[ip]
}

// Register replaces any previous policy for the source IP (and cuts its connections).
func (st *State) Register(ip string, p Policy) {
	if p.Mode == "" {
		p.Mode = "enforce"
	}
	st.mu.Lock()
	old := st.byIP[ip]
	st.byIP[ip] = &session{pol: p, conns: map[io.Closer]struct{}{}}
	st.mu.Unlock()
	if old != nil {
		old.revoke()
	}
}

// Revoke removes the source IP's policy and closes its live connections.
func (st *State) Revoke(ip string) (int, bool) {
	st.mu.Lock()
	s := st.byIP[ip]
	delete(st.byIP, ip)
	st.mu.Unlock()
	if s == nil {
		return 0, false
	}
	return s.revoke(), true
}

func (st *State) emit(e Event) {
	st.mu.Lock()
	st.seq[e.Sandbox]++
	e.Seq = st.seq[e.Sandbox]
	evs := append(st.events[e.Sandbox], e)
	if len(evs) > maxEvents {
		evs = evs[len(evs)-maxEvents:]
	}
	st.events[e.Sandbox] = evs
	st.mu.Unlock()
	if st.log != nil {
		st.log(e)
	}
}

func (st *State) Events(sandbox string, after int) []Event {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := []Event{}
	for _, e := range st.events[sandbox] {
		if e.Seq > after {
			out = append(out, e)
		}
	}
	return out
}

// resolve picks the address to dial. Every resolved address must be public (unless the
// host is a test fixture), and the proxy dials that exact address, so a DNS answer that
// changes between check and connect (rebinding) can't steer it somewhere private.
func (st *State) resolve(ctx context.Context, host string, port int) (string, error) {
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		addrs = []netip.Addr{a}
	} else {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ips, err := st.resolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return "", fmt.Errorf("dns: %v", err)
		}
		addrs = ips
	}
	if !st.privateOK[normHost(host)] {
		for _, a := range addrs {
			if forbidden(a) {
				return "", fmt.Errorf("private or reserved address %s", a)
			}
		}
	}
	return net.JoinHostPort(addrs[0].Unmap().String(), strconv.Itoa(port)), nil
}
