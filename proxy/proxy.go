package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// cancelCloser lets Revoke cancel an in-flight plain-HTTP request (a pointer, so it can key a map).
type cancelCloser struct{ cancel context.CancelFunc }

func (c *cancelCloser) Close() error { c.cancel(); return nil }

// target returns the host and port a proxied request is for.
func target(r *http.Request) (string, int, bool) {
	hp := r.Host
	def := 443
	if r.Method != http.MethodConnect {
		if r.URL.Host == "" || r.URL.Scheme != "http" {
			return "", 0, false // not a proxy request
		}
		hp, def = r.URL.Host, 80
	}
	h, ps, err := net.SplitHostPort(hp)
	if err != nil {
		return normHost(hp), def, hp != ""
	}
	p, err := strconv.Atoi(ps)
	return normHost(h), p, err == nil && p > 0 && p < 65536
}

func (st *State) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	start := time.Now()
	host, port, ok := target(r)
	if !ok {
		http.Error(w, "cubicle egress proxy: send proxy requests only", http.StatusBadRequest)
		return
	}
	ev := Event{Time: start.UTC(), SourceIP: ip, Method: r.Method, Host: host, Port: port, Sandbox: "unregistered"}
	finish := func(code int, reason string) {
		ev.Status, ev.Reason, ev.DurationMs = code, reason, time.Since(start).Milliseconds()
		st.emit(ev)
	}
	deny := func(reason string) {
		ev.Decision = "blocked"
		http.Error(w, "cubicle egress proxy: blocked: "+reason, http.StatusForbidden)
		finish(http.StatusForbidden, reason)
	}
	ses := st.lookup(ip)
	if ses == nil {
		deny("source is not a registered sandbox")
		return
	}
	ev.Sandbox, ev.Decision = ses.pol.Sandbox, "allowed"
	if !ses.pol.allowed(host, port) {
		if ses.pol.Mode != "learn" {
			deny("not on the allowlist")
			return
		}
		ev.Decision = "learned"
	}
	addr, err := st.resolve(r.Context(), host, port)
	if err != nil {
		deny(err.Error())
		return
	}
	if r.Method == http.MethodConnect {
		if names := grants(ses.pol, host); len(names) > 0 && st.mitm != nil {
			st.intercept(w, ses, &ev, host, addr, names, finish)
			return
		}
		st.tunnel(w, ses, &ev, addr, finish)
	} else {
		st.forward(w, r, ses, &ev, addr, finish)
	}
}

// tunnel relays CONNECT bytes end to end. The proxy sees host, port and byte counts only.
func (st *State) tunnel(w http.ResponseWriter, ses *session, ev *Event, addr string, finish func(int, string)) {
	ev.TLS = "tunnel"
	up, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		http.Error(w, "cubicle egress proxy: upstream unreachable", http.StatusBadGateway)
		finish(http.StatusBadGateway, "dial: "+err.Error())
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		finish(http.StatusInternalServerError, "hijack unsupported")
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		up.Close()
		finish(http.StatusInternalServerError, "hijack: "+err.Error())
		return
	}
	if !ses.track(client, up) {
		client.Close()
		up.Close()
		finish(http.StatusForbidden, "revoked")
		return
	}
	defer ses.untrack(client, up)
	client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { ev.BytesUp, _ = io.Copy(up, buf); up.Close(); client.Close(); wg.Done() }()
	sniff := &headRecorder{r: up, max: 4096}
	go func() { ev.BytesDown, _ = io.Copy(client, sniff); up.Close(); client.Close(); wg.Done() }()
	wg.Wait()
	ev.TLS = "tunnel; " + serverKX(sniff.head())
	reason := ""
	if ses.isRevoked() {
		reason = "revoked"
	}
	finish(http.StatusOK, reason)
}

var hopHeaders = []string{"Connection", "Proxy-Connection", "Proxy-Authorization", "Proxy-Authenticate",
	"Keep-Alive", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

// forward relays one plain-HTTP request to the address already checked.
func (st *State) forward(w http.ResponseWriter, r *http.Request, ses *session, ev *Event, addr string, finish func(int, string)) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := &cancelCloser{cancel}
	if !ses.track(stop) {
		http.Error(w, "cubicle egress proxy: revoked", http.StatusForbidden)
		finish(http.StatusForbidden, "revoked")
		return
	}
	defer ses.untrack(stop)
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
		}}
	out := r.Clone(ctx)
	out.RequestURI = ""
	for _, h := range hopHeaders {
		out.Header.Del(h)
	}
	body := &countReader{r: r.Body}
	out.Body = body
	resp, err := tr.RoundTrip(out)
	if err != nil {
		http.Error(w, "cubicle egress proxy: upstream error", http.StatusBadGateway)
		ev.BytesUp = body.n
		finish(http.StatusBadGateway, "upstream: "+err.Error())
		return
	}
	defer resp.Body.Close()
	for _, h := range hopHeaders {
		resp.Header.Del(h)
	}
	for k, vs := range resp.Header {
		w.Header()[k] = vs
	}
	w.WriteHeader(resp.StatusCode)
	ev.BytesDown, _ = io.Copy(flushWriter{w}, resp.Body) // stream, don't buffer to the end
	ev.BytesUp = body.n
	reason := ""
	if ses.isRevoked() {
		reason = "revoked"
	}
	finish(resp.StatusCode, reason)
}

type flushWriter struct{ w http.ResponseWriter }

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if fl, ok := f.w.(http.Flusher); ok {
		fl.Flush()
	}
	return n, err
}

type countReader struct {
	r io.ReadCloser
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	if c.r == nil {
		return 0, io.EOF
	}
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (c *countReader) Close() error {
	if c.r == nil {
		return nil
	}
	return c.r.Close()
}
