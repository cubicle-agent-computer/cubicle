// Package aws is a small, dependency-free client for the few AWS APIs Cubicle uses:
// S3 (audit logs and receipts), Secrets Manager (injected secrets), KMS (receipt signing)
// and STS (IRSA web identity). It signs with SigV4 and works against real AWS or any
// compatible endpoint (moto locally), selected by Config.Endpoint.
package aws

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type Credentials struct {
	AccessKeyID, SecretAccessKey, SessionToken string
	Expires                                    time.Time
}

// Config selects region, endpoint and credentials. With Endpoint empty, real AWS regional
// endpoints are used. Credentials come from AWS_ACCESS_KEY_ID/AWS_SECRET_ACCESS_KEY
// (/AWS_SESSION_TOKEN), or from IRSA (AWS_ROLE_ARN + AWS_WEB_IDENTITY_TOKEN_FILE).
type Config struct {
	Region   string
	Endpoint string // e.g. http://moto:5000 (all services on one endpoint)
	HTTP     *http.Client

	mu    sync.Mutex
	creds Credentials
	now   func() time.Time
}

// FromEnv reads AWS_REGION (or AWS_DEFAULT_REGION) and CUBICLE_AWS_ENDPOINT.
func FromEnv() *Config {
	r := os.Getenv("AWS_REGION")
	if r == "" {
		r = os.Getenv("AWS_DEFAULT_REGION")
	}
	if r == "" {
		r = "us-east-1"
	}
	return &Config{Region: r, Endpoint: strings.TrimRight(os.Getenv("CUBICLE_AWS_ENDPOINT"), "/")}
}

func (c *Config) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *Config) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *Config) host(service string) string {
	if c.Endpoint != "" {
		return c.Endpoint
	}
	return fmt.Sprintf("https://%s.%s.amazonaws.com", service, c.Region)
}

func (c *Config) credentials(ctx context.Context) (Credentials, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.creds.AccessKeyID != "" && (c.creds.Expires.IsZero() || time.Until(c.creds.Expires) > 5*time.Minute) {
		return c.creds, nil
	}
	if id := os.Getenv("AWS_ACCESS_KEY_ID"); id != "" {
		c.creds = Credentials{AccessKeyID: id, SecretAccessKey: os.Getenv("AWS_SECRET_ACCESS_KEY"), SessionToken: os.Getenv("AWS_SESSION_TOKEN")}
		return c.creds, nil
	}
	role, tokFile := os.Getenv("AWS_ROLE_ARN"), os.Getenv("AWS_WEB_IDENTITY_TOKEN_FILE")
	if role == "" || tokFile == "" {
		return Credentials{}, errors.New("aws: no credentials (set AWS_ACCESS_KEY_ID or IRSA's AWS_ROLE_ARN + AWS_WEB_IDENTITY_TOKEN_FILE)")
	}
	tok, err := os.ReadFile(tokFile)
	if err != nil {
		return Credentials{}, err
	}
	cr, err := c.assumeRoleWithWebIdentity(ctx, role, strings.TrimSpace(string(tok)))
	if err != nil {
		return Credentials{}, err
	}
	c.creds = cr
	return cr, nil
}

// assumeRoleWithWebIdentity is unsigned: the web identity token is the credential.
func (c *Config) assumeRoleWithWebIdentity(ctx context.Context, role, token string) (Credentials, error) {
	q := url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "Version": {"2011-06-15"}, "RoleArn": {role},
		"RoleSessionName": {"cubicle"}, "WebIdentityToken": {token}}
	req, _ := http.NewRequestWithContext(ctx, "POST", c.host("sts"), strings.NewReader(q.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.client().Do(req)
	if err != nil {
		return Credentials{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return Credentials{}, fmt.Errorf("sts: reading response: %w", err)
	}
	if resp.StatusCode != 200 {
		return Credentials{}, fmt.Errorf("sts: %s: %s", resp.Status, b)
	}
	var r struct {
		Creds struct {
			AccessKeyId, SecretAccessKey, SessionToken string
			Expiration                                 time.Time
		} `xml:"AssumeRoleWithWebIdentityResult>Credentials"`
	}
	if err := xml.Unmarshal(b, &r); err != nil {
		return Credentials{}, err
	}
	return Credentials{r.Creds.AccessKeyId, r.Creds.SecretAccessKey, r.Creds.SessionToken, r.Creds.Expiration}, nil
}

func sha256hex(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func hmacSHA256(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// uriEncode is SigV4's encoding: unreserved characters stay, everything else is %XX.
func uriEncode(s string, keepSlash bool) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && keepSlash:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// Sign adds SigV4 headers to req for service in region. body is the exact payload.
func Sign(req *http.Request, body []byte, service, region string, cr Credentials, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	day := amzDate[:8]
	payloadHash := sha256hex(body)
	req.Header.Set("X-Amz-Date", amzDate)
	if service == "s3" {
		req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	}
	if cr.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", cr.SessionToken)
	}
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	// Canonical headers: host plus every x-amz-* and content-type header, sorted.
	hdrs := map[string]string{"host": host}
	for k, v := range req.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-amz-") || lk == "content-type" || lk == "content-md5" {
			hdrs[lk] = strings.TrimSpace(strings.Join(v, ","))
		}
	}
	names := make([]string, 0, len(hdrs))
	for k := range hdrs {
		names = append(names, k)
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, k := range names {
		ch.WriteString(k + ":" + hdrs[k] + "\n")
	}
	signed := strings.Join(names, ";")
	// Canonical query: sorted, SigV4-encoded.
	q := req.URL.Query()
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var qs []string
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			qs = append(qs, uriEncode(k, false)+"="+uriEncode(v, false))
		}
	}
	path := req.URL.EscapedPath()
	if p, err := url.PathUnescape(path); err == nil {
		path = uriEncode(p, true)
		if service != "s3" { // other services double-encode
			path = uriEncode(path, true)
		}
	}
	if path == "" {
		path = "/"
	}
	canon := strings.Join([]string{req.Method, path, strings.Join(qs, "&"), ch.String(), signed, payloadHash}, "\n")
	scope := day + "/" + region + "/" + service + "/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256hex([]byte(canon))
	k := hmacSHA256([]byte("AWS4"+cr.SecretAccessKey), day)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		cr.AccessKeyID, scope, signed, sig))
}

// do sends a signed request and returns the body, or an error with AWS's message.
func (c *Config) do(ctx context.Context, service, method, rawURL string, body []byte, hdr map[string]string) ([]byte, http.Header, error) {
	cr, err := c.credentials(ctx)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	Sign(req, body, service, c.Region, cr, c.clock())
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil { // a short body (fewer bytes than Content-Length) ends here, not as a result
		return nil, nil, fmt.Errorf("%s: reading response: %w", service, err)
	}
	if resp.StatusCode >= 300 {
		return b, resp.Header, &Error{Service: service, Status: resp.StatusCode, Body: string(b)}
	}
	return b, resp.Header, nil
}

type Error struct {
	Service string
	Status  int
	Body    string
}

func (e *Error) Error() string {
	b := e.Body
	if len(b) > 300 {
		b = b[:300]
	}
	return fmt.Sprintf("aws %s: %d %s", e.Service, e.Status, b)
}

// jsonCall is the JSON 1.1 protocol used by KMS and Secrets Manager.
func (c *Config) jsonCall(ctx context.Context, service, target string, body []byte) ([]byte, error) {
	b, _, err := c.do(ctx, service, "POST", c.host(service)+"/", body, map[string]string{
		"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": target})
	return b, err
}
