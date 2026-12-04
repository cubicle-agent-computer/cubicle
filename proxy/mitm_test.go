package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestScrubReaderStraddle(t *testing.T) {
	secret := []byte("s3cr3t-value-0123456789")
	pairs := [][2][]byte{{[]byte("PH"), secret}}
	src := bytes.Repeat([]byte("abc"), 5000)
	src = append(src, secret...)
	src = append(src, []byte("tail")...)
	src = append(secret, src...)
	// OneByteReader forces every possible split point.
	got, err := io.ReadAll(newScrubReader(io.NopCloser(iotest.OneByteReader(bytes.NewReader(src))), pairs))
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.ReplaceAll(src, secret, []byte("PH"))
	if !bytes.Equal(got, want) {
		t.Fatalf("scrubbed output wrong (len %d want %d)", len(got), len(want))
	}
	if bytes.Contains(got, secret) {
		t.Fatal("secret leaked")
	}
}

// writeCA creates a throwaway CA in dir and returns its cert pool.
func writeCA(t *testing.T, dir string) *x509.CertPool {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	kb, _ := x509.MarshalECPrivateKey(key)
	os.WriteFile(filepath.Join(dir, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(filepath.Join(dir, "ca.key"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
	pool := x509.NewCertPool()
	c, _ := x509.ParseCertificate(der)
	pool.AddCert(c)
	return pool
}

func TestInterceptInjectsAndScrubs(t *testing.T) {
	const real = "ghp_REALVALUE_never_seen_by_agent"
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := r.Header.Get("Authorization")
		h := sha256.Sum256([]byte(a))
		w.Header().Set("X-Echo", a)
		fmt.Fprintf(w, `{"auth":%q,"sha":%q,"q":%q}`, a, hex.EncodeToString(h[:]), r.URL.RawQuery)
	}))
	defer up.Close()
	dir := t.TempDir()
	pool := writeCA(t, dir)
	os.WriteFile(filepath.Join(dir, "extra.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: up.Certificate().Raw}), 0o600)
	os.MkdirAll(filepath.Join(dir, "secrets"), 0o700)
	os.WriteFile(filepath.Join(dir, "secrets", "GH_TOKEN"), []byte(real+"\n"), 0o600)
	in, err := NewInterceptor(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key"), filepath.Join(dir, "secrets"), filepath.Join(dir, "extra.pem"))
	if err != nil {
		t.Fatal(err)
	}
	st, px := harness(t, "127.0.0.1")
	st.mitm = in
	hp := up.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(hp)
	st.Register("127.0.0.1", Policy{Sandbox: "sbx-s", Allow: []string{"127.0.0.1:" + port},
		Secrets: []Grant{{Name: "GH_TOKEN", Host: "127.0.0.1"}}})
	pu, _ := url.Parse(px.URL)
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(pu),
		TLSClientConfig: &tls.Config{RootCAs: pool}}}
	req, _ := http.NewRequest("GET", "https://"+hp+"/x?token="+Placeholder("GH_TOKEN"), nil)
	req.Header.Set("Authorization", "Bearer "+Placeholder("GH_TOKEN"))
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	want := sha256.Sum256([]byte("Bearer " + real))
	if !strings.Contains(string(b), hex.EncodeToString(want[:])) {
		t.Fatalf("upstream did not receive the real secret: %s", b)
	}
	if strings.Contains(string(b), real) || strings.Contains(resp.Header.Get("X-Echo"), real) {
		t.Fatalf("real secret reached the agent: %s / %s", b, resp.Header.Get("X-Echo"))
	}
	if !strings.Contains(string(b), Placeholder("GH_TOKEN")) {
		t.Fatalf("expected placeholder back: %s", b)
	}
	deadline := time.Now().Add(2 * time.Second)
	var evs []Event
	for time.Now().Before(deadline) {
		c.CloseIdleConnections()
		if evs = st.Events("sbx-s", 0); len(evs) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(evs) != 1 || len(evs[0].Secrets) != 1 || !strings.HasPrefix(evs[0].TLS, "intercepted") ||
		!strings.Contains(evs[0].TLS, "upstream X25519MLKEM768") {
		t.Fatalf("event: %+v", evs)
	}
}
