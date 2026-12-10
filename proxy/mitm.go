package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/cubicle-agent-computer/cubicle/aws"
)

// Placeholder is what the agent sees and sends instead of a secret's value.
func Placeholder(name string) string { return "cubicle-secret-" + name }

var secretName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

// Interceptor terminates TLS only for hosts that have a secret grant, swaps placeholders
// for real values on the way out, and scrubs real values from responses on the way back.
// Everything else stays an end-to-end CONNECT tunnel.
type Interceptor struct {
	ca         *x509.Certificate
	caKey      any
	secretsDir string
	roots      *x509.CertPool // upstream trust: system roots plus any extra (test fixture)
	mu         sync.Mutex
	leaves     map[string]*tls.Certificate
	// Secrets Manager source (nil: read files from secretsDir). Values are cached for ttl,
	// so a rotated secret is picked up without a restart.
	sm       *aws.Config
	smPrefix string
	ttl      time.Duration
	cache    map[string]cached
}

type cached struct {
	v  []byte
	at time.Time
}

// UseSecretsManager switches the secret source to AWS Secrets Manager, reading
// <prefix><NAME> (e.g. cubicle/egress/GH_TOKEN).
func (in *Interceptor) UseSecretsManager(cfg *aws.Config, prefix string, ttl time.Duration) {
	in.sm, in.smPrefix, in.ttl, in.cache = cfg, prefix, ttl, map[string]cached{}
}

func NewInterceptor(caCert, caKey, secretsDir, extraRoots string) (*Interceptor, error) {
	pair, err := tls.LoadX509KeyPair(caCert, caKey)
	if err != nil {
		return nil, err
	}
	ca, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, err
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	if extraRoots != "" {
		b, err := os.ReadFile(extraRoots)
		if err != nil || !roots.AppendCertsFromPEM(b) {
			return nil, fmt.Errorf("extra roots %s: %v", extraRoots, err)
		}
	}
	return &Interceptor{ca: ca, caKey: pair.PrivateKey, secretsDir: secretsDir, roots: roots,
		leaves: map[string]*tls.Certificate{}}, nil
}

// leaf returns a short-lived certificate for host, signed by the Cubicle CA.
func (in *Interceptor) leaf(host string) (*tls.Certificate, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if c := in.leaves[host]; c != nil && time.Until(c.Leaf.NotAfter) > time.Hour {
		return c, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host},
		NotBefore: time.Now().Add(-5 * time.Minute), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		tpl.IPAddresses = []net.IP{ip}
	} else {
		tpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, in.ca, &key.PublicKey, in.caKey)
	if err != nil {
		return nil, err
	}
	leaf, _ := x509.ParseCertificate(der)
	c := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
	in.leaves[host] = c
	return c, nil
}

func (in *Interceptor) secret(name string) ([]byte, error) {
	if !secretName.MatchString(name) {
		return nil, errors.New("bad secret name")
	}
	if in.sm != nil {
		in.mu.Lock()
		c, ok := in.cache[name]
		in.mu.Unlock()
		if ok && time.Since(c.at) < in.ttl {
			return c.v, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		v, err := in.sm.GetSecretValue(ctx, in.smPrefix+name)
		if err != nil {
			return nil, err
		}
		in.mu.Lock()
		in.cache[name] = cached{[]byte(v), time.Now()}
		in.mu.Unlock()
		return []byte(v), nil
	}
	b, err := os.ReadFile(filepath.Join(in.secretsDir, name))
	return bytes.TrimRight(b, "\r\n"), err
}

// grants returns the secret names granted for host.
func grants(p Policy, host string) []string {
	var out []string
	for _, g := range p.Secrets {
		if normHost(g.Host) == host {
			out = append(out, g.Name)
		}
	}
	return out
}

// intercept serves HTTP/1.1 over a TLS connection the proxy terminates itself.
func (st *State) intercept(w http.ResponseWriter, ses *session, ev *Event, host, addr string, names []string, finish func(int, string)) {
	in := st.mitm
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		finish(http.StatusInternalServerError, "hijack unsupported")
		return
	}
	raw, rbuf, err := hj.Hijack()
	if err != nil {
		finish(http.StatusInternalServerError, "hijack: "+err.Error())
		return
	}
	if !ses.track(raw) {
		raw.Close()
		finish(http.StatusForbidden, "revoked")
		return
	}
	defer ses.untrack(raw)
	defer raw.Close()
	raw.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	tc := tls.Server(&prefixConn{Conn: raw, r: rbuf.Reader}, &tls.Config{
		MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return in.leaf(host) },
	})
	tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.Handshake(); err != nil {
		finish(http.StatusOK, "client TLS handshake: "+err.Error())
		return
	}
	tc.SetDeadline(time.Time{})
	clientKX := tc.ConnectionState().CurveID.String()

	// Real values for this host, loaded once per connection.
	var pairs [][2][]byte // {placeholder, value}
	for _, n := range names {
		v, err := in.secret(n)
		if err != nil || len(v) == 0 {
			ev.Reason = "secret " + n + " unavailable"
			continue
		}
		pairs = append(pairs, [2][]byte{[]byte(Placeholder(n)), v})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := &cancelCloser{cancel}
	ses.track(stop)
	defer ses.untrack(stop)
	tr := &http.Transport{Proxy: nil, ForceAttemptHTTP2: false,
		TLSClientConfig: &tls.Config{ServerName: host, RootCAs: in.roots, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
		}}
	defer tr.CloseIdleConnections()
	used := map[string]bool{}
	upKX, status := "", 0
	br := bufio.NewReader(tc)
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			break
		}
		body := &countReader{r: req.Body}
		out := req.Clone(ctx)
		out.RequestURI, out.Body = "", body
		out.URL.Scheme, out.URL.Host = "https", req.Host
		for _, h := range hopHeaders {
			out.Header.Del(h)
		}
		for i, pr := range pairs {
			if swap(out, pr[0], pr[1]) {
				used[names[i]] = true
			}
		}
		resp, err := tr.RoundTrip(out)
		ev.BytesUp += body.n
		if err != nil {
			io.WriteString(tc, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			ev.Reason = "upstream: " + err.Error()
			status = http.StatusBadGateway
			break
		}
		if resp.TLS != nil {
			upKX = resp.TLS.CurveID.String()
		}
		status = resp.StatusCode
		for _, h := range hopHeaders {
			resp.Header.Del(h)
		}
		for k, vs := range resp.Header {
			for i := range vs {
				for _, pr := range pairs {
					vs[i] = strings.ReplaceAll(vs[i], string(pr[1]), string(pr[0]))
				}
			}
			resp.Header[k] = vs
		}
		n, err := writeResponse(tc, req, resp, pairs)
		ev.BytesDown += n
		if err != nil || req.Close {
			break
		}
	}
	for _, n := range names {
		if used[n] {
			ev.Secrets = append(ev.Secrets, n)
		}
	}
	ev.TLS = "intercepted; client " + clientKX + "; upstream " + upKX
	if ses.isRevoked() {
		ev.Reason = "revoked"
	}
	finish(status, ev.Reason)
}

// writeResponse sends resp to the client, scrubbing secrets from the body and streaming it
// chunk by chunk (Response.Write would buffer a chunked body until the end).
func writeResponse(w io.Writer, req *http.Request, resp *http.Response, pairs [][2][]byte) (int64, error) {
	defer resp.Body.Close()
	c := resp.StatusCode
	noBody := req.Method == http.MethodHead || c == http.StatusNoContent || c == http.StatusNotModified || c/100 == 1
	if !noBody {
		resp.Header.Del("Content-Length")
		resp.Header.Set("Transfer-Encoding", "chunked")
	}
	if req.Close {
		resp.Header.Set("Connection", "close")
	}
	if _, err := fmt.Fprintf(w, "HTTP/1.1 %03d %s\r\n", c, http.StatusText(c)); err != nil {
		return 0, err
	}
	if err := resp.Header.Write(w); err != nil {
		return 0, err
	}
	if _, err := io.WriteString(w, "\r\n"); err != nil || noBody {
		return 0, err
	}
	cw := httputil.NewChunkedWriter(w)
	n, err := io.Copy(cw, newScrubReader(resp.Body, pairs))
	if err != nil {
		return n, err
	}
	if err := cw.Close(); err != nil {
		return n, err
	}
	_, err = io.WriteString(w, "\r\n")
	return n, err
}

// swap replaces a placeholder with the real value in the request line's query and headers.
// Bodies are not rewritten in v0.
func swap(r *http.Request, ph, val []byte) bool {
	hit := false
	p, v := string(ph), string(val)
	if strings.Contains(r.URL.RawQuery, p) {
		r.URL.RawQuery = strings.ReplaceAll(r.URL.RawQuery, p, v)
		hit = true
	}
	for k, vs := range r.Header {
		for i := range vs {
			if strings.Contains(vs[i], p) {
				vs[i] = strings.ReplaceAll(vs[i], p, v)
				hit = true
			}
		}
		r.Header[k] = vs
	}
	return hit
}

// scrubReader replaces every real secret value in a stream with its placeholder, even when
// a value straddles two reads: it holds back the last (longest value - 1) bytes until more
// data arrives, so a partial match is never released.
type scrubReader struct {
	r     io.ReadCloser
	pairs [][2][]byte
	keep  int
	buf   []byte
	out   []byte
	chunk []byte
	eof   bool
}

func newScrubReader(r io.ReadCloser, pairs [][2][]byte) io.ReadCloser {
	keep := 0
	for _, p := range pairs {
		if len(p[1])-1 > keep {
			keep = len(p[1]) - 1
		}
	}
	return &scrubReader{r: r, pairs: pairs, keep: keep, chunk: make([]byte, 32<<10)}
}

func (s *scrubReader) Read(p []byte) (int, error) {
	for len(s.out) == 0 {
		if s.eof {
			if len(s.buf) == 0 {
				return 0, io.EOF
			}
			s.out, s.buf = s.replace(s.buf), nil
			break
		}
		n, err := s.r.Read(s.chunk)
		s.buf = s.replace(append(s.buf, s.chunk[:n]...))
		if err == io.EOF {
			s.eof = true
		} else if err != nil {
			return 0, err
		}
		if cut := len(s.buf) - s.keep; cut > 0 {
			s.out = append(s.out, s.buf[:cut]...)
			s.buf = append([]byte(nil), s.buf[cut:]...)
		}
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	return n, nil
}

func (s *scrubReader) replace(b []byte) []byte {
	for _, pr := range s.pairs {
		b = bytes.ReplaceAll(b, pr[1], pr[0])
	}
	return b
}

func (s *scrubReader) Close() error { return s.r.Close() }

// prefixConn replays bytes already buffered by the HTTP server before the hijack.
type prefixConn struct {
	net.Conn
	r io.Reader
}

func (c *prefixConn) Read(p []byte) (int, error) { return c.r.Read(p) }
