// Command api is the Cubicle control API v0: create / exec / read-file / write-file / destroy.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/learn"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
	"github.com/cubicle-agent-computer/cubicle/api/replay"
	"github.com/cubicle-agent-computer/cubicle/aws"
)

type Server struct {
	kube   Backend
	key    string
	rec    *audit.Recorder
	mu     sync.Mutex
	pods   map[string]string              // sandbox id -> pod
	snap   map[string]map[string]FileInfo // sandbox id -> last file snapshot
	smu    map[string]*sync.Mutex         // per-sandbox: serialises snapshot diffs
	ips    map[string]string              // sandbox id -> pod IP (the proxy's identity for it)
	egress *Egress
	nmu    sync.Mutex              // serialises network-event pulls
	netCur map[string]NetCursor    // sandbox id -> how far its proxy events are recorded
	snapAt map[string]time.Time    // sandbox id -> when the last snapshot was taken
	pols   map[string]EgressPolicy // sandbox id -> its registered policy (for re-registration)
	// revoked holds sandboxes whose network is cut but whose kill isn't confirmed: only
	// revoke (to retry) and destroy reach them.
	revoked map[string]bool
	signer  receipt.Keys   // signs receipts (ECDSA P-384 + ML-DSA-65)
	ship    *shipper       // copies audit batches and signed receipts to S3 (optional)
	public  string         // base URL for Replay links in receipts (optional)
	review  *reviewProfile // non-nil: this instance serves only POST /reviews (review.go)
}

func main() {
	key := os.Getenv("CUBICLE_API_KEY")
	if key == "" {
		log.Fatal("CUBICLE_API_KEY must be set")
	}
	addr := os.Getenv("CUBICLE_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8787"
	}
	dir := os.Getenv("CUBICLE_AUDIT_DIR")
	if dir == "" {
		dir = ".cache/audit"
	}
	rec, err := audit.NewRecorder(dir)
	if err != nil {
		log.Fatal(err)
	}
	review, err := reviewProfileFromEnv(os.Getenv, addr, key)
	if err != nil {
		log.Fatalf("review profile: %v", err)
	}
	var backend Backend = Kube{Namespace: "cubicle-sandboxes", Pool: "python-pool"}
	if os.Getenv("CUBICLE_BACKEND") == "docker" {
		d := Docker{Image: os.Getenv("CUBICLE_DOCKER_IMAGE"), Runtime: os.Getenv("CUBICLE_DOCKER_RUNTIME"),
			Network: os.Getenv("CUBICLE_DOCKER_NETWORK"), Proxy: os.Getenv("CUBICLE_DOCKER_PROXY"), CADir: os.Getenv("CUBICLE_DOCKER_CA_DIR")}
		if d.Network != "" && (d.Proxy == "" || d.CADir == "") {
			log.Fatal("CUBICLE_DOCKER_NETWORK needs CUBICLE_DOCKER_PROXY and CUBICLE_DOCKER_CA_DIR")
		}
		if d.Image == "" {
			d.Image = "python:3.12-slim"
		}
		if d.Runtime == "" {
			if d.Runtime, err = DockerRuntime(context.Background()); err != nil {
				log.Fatal(err)
			}
		}
		if d.Runtime != "runsc" {
			log.Printf("WARNING: docker runtime %q shares the host kernel; install gVisor (runsc) for real isolation", d.Runtime)
		}
		netw := "no network"
		if d.Network != "" {
			netw = "network " + d.Network + " via proxy " + d.Proxy
		}
		log.Printf("docker backend: image %s, runtime %s, %s", d.Image, d.Runtime, netw)
		backend = d
	}
	s := &Server{kube: backend, key: key, rec: rec,
		pods: map[string]string{}, snap: map[string]map[string]FileInfo{}, smu: map[string]*sync.Mutex{},
		ips: map[string]string{}, netCur: map[string]NetCursor{}, snapAt: map[string]time.Time{}, pols: map[string]EgressPolicy{},
		revoked: map[string]bool{}, public: os.Getenv("CUBICLE_PUBLIC_URL"), review: review,
		egress: &Egress{URL: os.Getenv("CUBICLE_EGRESS_URL"), Token: os.Getenv("CUBICLE_EGRESS_TOKEN")}}
	keyPath := os.Getenv("CUBICLE_RECEIPT_KEY")
	if keyPath == "" {
		keyPath = ".cache/receipt-key.pem"
	}
	cloud := aws.FromEnv()
	if kmsKey := os.Getenv("CUBICLE_RECEIPT_KMS_KEY"); kmsKey != "" {
		ks, err := newKMSSigner(context.Background(), cloud, kmsKey)
		if err != nil {
			log.Fatalf("receipt KMS key %s: %v", kmsKey, err)
		}
		s.signer.EC, keyPath = ks, "kms:"+kmsKey
	} else if s.signer.EC, err = receipt.LoadOrCreateKey(keyPath); err != nil {
		log.Fatalf("receipt key: %v", err)
	}
	if b := os.Getenv("CUBICLE_AUDIT_BUCKET"); b != "" {
		s.ship = newShipper(cloud, b)
		rec.Sink = s.ship.AuditSink
		log.Printf("audit logs and signed receipts also go to s3://%s (endpoint %q)", b, cloud.Endpoint)
	}
	pqPath := os.Getenv("CUBICLE_RECEIPT_PQ_KEY")
	if pqPath == "" { // next to the local ECDSA key (also when the ECDSA key is in KMS)
		pqPath = strings.TrimSuffix(os.Getenv("CUBICLE_RECEIPT_KEY"), ".pem") + "-mldsa.pem"
		if os.Getenv("CUBICLE_RECEIPT_KEY") == "" {
			pqPath = ".cache/receipt-key-mldsa.pem"
		}
	}
	if s.signer.PQ, err = receipt.LoadOrCreatePQKey(pqPath); err != nil {
		log.Fatalf("receipt ML-DSA key: %v", err)
	}
	pub := s.signer.Public()
	log.Printf("receipt signing keys %s (%s, keyid %s) and %s (%s, keyid %s)", keyPath, receipt.Alg, receipt.KeyID(pub.EC),
		pqPath, receipt.AlgPQ, receipt.KeyIDPQ(pub.PQ))
	log.Printf("audit log dir %s", dir)
	if s.egress.Enabled() {
		log.Printf("egress proxy admin %s", s.egress.URL)
		go s.watchEgress(2 * time.Second)
	} else {
		log.Printf("no egress proxy configured: sandboxes get no network")
	}
	if s.review != nil {
		log.Printf("review profile: POST /reviews only, approved manifest sha256 %s", s.review.manifestSHA)
	}
	log.Printf("cubicle api listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, s.routes()))
}

func (s *Server) routes() http.Handler {
	m := http.NewServeMux()
	if s.review != nil {
		// The review instance has no agent sessions: no create, exec, files or accept.
		s.reviewRoutes(m)
	} else {
		s.sessionRoutes(m)
	}
	m.HandleFunc("GET /receipt-key.pem", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-pem-file")
		w.Write(receipt.PublicPEM(s.signer.Public()))
	})
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	return s.auth(m)
}

func (s *Server) sessionRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /sandboxes", s.create)
	m.HandleFunc("POST /sandboxes/{id}/exec", s.exec)
	m.HandleFunc("PUT /sandboxes/{id}/files", s.writeFile)
	m.HandleFunc("GET /sandboxes/{id}/files", s.readFile)
	m.HandleFunc("DELETE /sandboxes/{id}", s.destroy)
	m.HandleFunc("POST /sandboxes/{id}/revoke", s.revoke)
	m.HandleFunc("GET /sandboxes/{id}/receipt", s.receipt)
	m.HandleFunc("GET /sandboxes/{id}/policy", s.policy)
	m.HandleFunc("GET /sandboxes/{id}/replay", s.replay)
	m.HandleFunc("POST /sandboxes/{id}/accept", s.accept)
}

// auth is a stub: one shared key in a header. SSO comes later.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && r.URL.Path != "/receipt-key.pem" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-API-Key")), []byte(s.key)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	reply(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) pod(w http.ResponseWriter, r *http.Request) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.PathValue("id")
	p, ok := s.pods[id]
	if !ok {
		reply(w, http.StatusNotFound, map[string]string{"error": "no such sandbox"})
		return p, false
	}
	if s.revoked[id] && r.Method != http.MethodDelete && !strings.HasSuffix(r.URL.Path, "/revoke") {
		reply(w, http.StatusConflict, map[string]string{"error": "sandbox revoked; its kill is not confirmed: retry revoke"})
		return p, false
	}
	return p, true
}

// createReq is the optional body of POST /sandboxes: the sandbox's egress policy.
type createReq struct {
	Mode    string   `json:"mode"`    // enforce (default) | learn
	Allow   []string `json:"allow"`   // hosts the agent may reach through the proxy
	Secrets []Grant  `json:"secrets"` // secrets the proxy injects, each for one host
}

var secretNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

func placeholder(name string) string { return "cubicle-secret-" + name }

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": "body must be JSON: {\"mode\", \"allow\"}"})
			return
		}
	}
	if req.Mode == "" {
		req.Mode = "enforce"
	}
	if req.Mode != "enforce" && req.Mode != "learn" {
		reply(w, http.StatusBadRequest, map[string]string{"error": "mode must be enforce or learn"})
		return
	}
	for _, g := range req.Secrets {
		if !secretNameRE.MatchString(g.Name) || g.Host == "" {
			reply(w, http.StatusBadRequest, map[string]string{"error": "secrets: each needs a NAME ([A-Z0-9_]) and a host"})
			return
		}
		req.Allow = append(req.Allow, g.Host) // a grant implies the host is reachable
	}
	if (req.Mode == "learn" || len(req.Allow) > 0) && !s.egress.Enabled() {
		reply(w, http.StatusBadRequest, map[string]string{"error": "no egress proxy configured; sandboxes have no network"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	b := make([]byte, 4)
	rand.Read(b)
	id := "sbx-" + hex.EncodeToString(b)
	start := time.Now()
	pod, err := s.kube.Claim(ctx, id)
	if err != nil {
		s.kube.Release(context.Background(), id)
		fail(w, http.StatusInternalServerError, err)
		return
	}
	claimed := time.Since(start)
	if err := s.kube.WaitIsolated(ctx, pod); err != nil { // never hand out an unisolated sandbox
		s.kube.Release(context.Background(), id)
		fail(w, http.StatusInternalServerError, err)
		return
	}
	base, err := s.kube.Snapshot(ctx, pod)
	if err != nil {
		s.kube.Release(context.Background(), id)
		fail(w, http.StatusInternalServerError, err)
		return
	}
	ip := ""
	if s.egress.Enabled() {
		if ip, err = s.kube.PodIP(ctx, pod); err == nil {
			var boot string
			boot, err = s.egress.Register(ctx, ip, EgressPolicy{Sandbox: id, Mode: req.Mode, Allow: req.Allow, Secrets: req.Secrets})
			// Seed the cursor before the sandbox is handed out: a proxy restart before the
			// first read is then a boot change, not an empty list read as "no connections".
			if err == nil {
				s.nmu.Lock()
				s.netCur[id] = NetCursor{Boot: boot}
				s.nmu.Unlock()
			}
			s.mu.Lock()
			s.pols[id] = EgressPolicy{Sandbox: id, Mode: req.Mode, Allow: req.Allow, Secrets: req.Secrets}
			s.mu.Unlock()
		}
		if err != nil {
			s.kube.Release(context.Background(), id)
			fail(w, http.StatusBadGateway, err)
			return
		}
	}
	names, phs := []string{}, map[string]string{}
	for _, g := range req.Secrets {
		names = append(names, g.Name+"@"+g.Host)
		phs[g.Name] = placeholder(g.Name)
	}
	// A sandbox whose start can't be recorded is never handed out.
	if _, err := s.rec.Record(id, audit.Event{Type: "session_start", Time: start.UTC(), Mode: req.Mode, Allow: req.Allow, Secrets: names}); err != nil {
		if ip != "" {
			s.egress.Revoke(context.Background(), ip)
		}
		s.kube.Release(context.Background(), id)
		s.mu.Lock()
		delete(s.pols, id)
		s.mu.Unlock()
		s.nmu.Lock()
		delete(s.netCur, id)
		s.nmu.Unlock()
		fail(w, http.StatusInternalServerError, errAudit)
		return
	}
	s.mu.Lock()
	s.pods[id], s.snap[id], s.smu[id], s.ips[id], s.snapAt[id] = pod, base, &sync.Mutex{}, ip, time.Now().UTC()
	s.mu.Unlock()
	reply(w, http.StatusCreated, map[string]any{
		"id": id, "claim_ms": claimed.Milliseconds(), "ready_ms": time.Since(start).Milliseconds(),
		"egress":  map[string]any{"enabled": s.egress.Enabled(), "mode": req.Mode, "allow": req.Allow},
		"secrets": phs, // placeholders: send these; the proxy swaps in the real value for the granted host only
	})
}

func (s *Server) exec(w http.ResponseWriter, r *http.Request) {
	pod, ok := s.pod(w, r)
	if !ok {
		return
	}
	var req struct {
		Cmd     string `json:"cmd"`
		Timeout int    `json:"timeout_s"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Cmd == "" {
		reply(w, http.StatusBadRequest, map[string]string{"error": `body must be {"cmd": "..."}`})
		return
	}
	if req.Timeout <= 0 || req.Timeout > 600 {
		req.Timeout = 60
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(req.Timeout)*time.Second)
	defer cancel()
	start := time.Now().UTC()
	res, err := s.kube.Exec(ctx, pod, req.Cmd)
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	code := res.ExitCode
	id := r.PathValue("id")
	evs, err := s.rec.Record(id, audit.Event{Type: "exec", Time: start, Command: req.Cmd, ExitCode: &code,
		DurationMs: res.Millis, StdoutBytes: len(res.Stdout), StderrBytes: len(res.Stderr)})
	if err != nil {
		log.Printf("exec %s: %v", id, err)
		fail(w, http.StatusInternalServerError, errAudit)
		return
	}
	// A failed snapshot or proxy read is in the record (or keeps receipts unverified); the
	// command's result still goes back.
	if err := s.recordFileChanges(context.Background(), id, pod, evs[0].Seq); err != nil && !errors.Is(err, errSnapshot) {
		fail(w, http.StatusInternalServerError, errAudit)
		return
	}
	if err := s.recordNetwork(id); err != nil && !errors.Is(err, errNetUnread) {
		fail(w, http.StatusInternalServerError, errAudit)
		return
	}
	reply(w, http.StatusOK, res)
}

func (s *Server) writeFile(w http.ResponseWriter, r *http.Request) {
	pod, ok := s.pod(w, r)
	if !ok {
		return
	}
	res, err := s.kube.WriteFile(r.Context(), pod, r.URL.Query().Get("path"), http.MaxBytesReader(w, r.Body, 32<<20))
	if err != nil || res.ExitCode != 0 {
		reply(w, http.StatusBadGateway, map[string]any{"error": "write failed", "stderr": res.Stderr})
		return
	}
	if err := s.recordFileChanges(context.Background(), r.PathValue("id"), pod, 0); err != nil && !errors.Is(err, errSnapshot) {
		fail(w, http.StatusInternalServerError, errAudit)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) readFile(w http.ResponseWriter, r *http.Request) {
	pod, ok := s.pod(w, r)
	if !ok {
		return
	}
	res, err := s.kube.ReadFile(r.Context(), pod, r.URL.Query().Get("path"))
	if err != nil || res.ExitCode != 0 {
		reply(w, http.StatusNotFound, map[string]any{"error": "read failed", "stderr": res.Stderr})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write([]byte(res.Stdout))
}

func (s *Server) destroy(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.pod(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	// Network events must reach the log before the sandbox goes: if they can't be written,
	// keep it so destroy can be retried.
	netErr := s.recordNetwork(id)
	if netErr != nil && !errors.Is(netErr, errNetUnread) {
		fail(w, http.StatusInternalServerError, errAudit)
		return
	}
	s.mu.Lock()
	ip := s.ips[id]
	s.mu.Unlock()
	if ip != "" { // cut its network first, so a reused pod IP never inherits the policy
		if _, err := s.egress.Revoke(r.Context(), ip); err != nil {
			fail(w, http.StatusBadGateway, err)
			return
		}
		netErr = s.recordNetwork(id) // connections the revoke just closed
		if netErr != nil && !errors.Is(netErr, errNetUnread) {
			fail(w, http.StatusInternalServerError, errAudit)
			return
		}
	}
	if err := s.kube.Release(r.Context(), id); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	s.close(id)
	if _, err := s.rec.Record(id, closing(netErr, audit.Event{Type: "session_end"})...); err != nil {
		fail(w, http.StatusInternalServerError, fmt.Errorf("sandbox destroyed, but %w", errAudit))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// close ends the session's live state. It holds the network lock, so no proxy read is in
// flight: from here on the session's network record is final.
func (s *Server) close(id string) {
	s.nmu.Lock()
	defer s.nmu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pods, id)
	delete(s.snap, id)
	delete(s.smu, id)
	delete(s.ips, id)
	delete(s.snapAt, id)
	delete(s.pols, id)
	delete(s.revoked, id)
	delete(s.netCur, id)
}

// closing is the last record of a session: ev, after a note that network events were lost
// if the final drain could not read the proxy (it is never read again).
func closing(netErr error, ev audit.Event) []audit.Event {
	if errors.Is(netErr, errNetUnread) {
		return []audit.Event{{Type: "incomplete", Reason: "the egress proxy could not be read when the session closed; connection events after the last successful read are missing"}, ev}
	}
	return []audit.Event{ev}
}

// errAudit is what callers see when the audit log can't be written. The detail is logged.
var errAudit = errors.New("the audit log could not be written; this sandbox's record is incomplete")

// errSnapshot means the guest's file list couldn't be read. The last good snapshot is
// kept, so the changes are found by the next snapshot that works, but not when they were
// made: the record says it is incomplete, and no receipt from it is VERIFIED.
var errSnapshot = errors.New("file snapshot failed")

// recordFileChanges diffs the guest filesystem against the last snapshot and records one
// file event per change. Event time is the file's own mtime, so receipts can order edits
// against checks exactly when they ran as separate commands. The new snapshot replaces the
// old one only once its events are in the log.
func (s *Server) recordFileChanges(ctx context.Context, id, pod string, execSeq int) error {
	s.mu.Lock()
	m := s.smu[id]
	s.mu.Unlock()
	if m == nil {
		return nil
	}
	m.Lock()
	defer m.Unlock()
	taken := time.Now().UTC()
	cur, err := s.kube.Snapshot(ctx, pod)
	if errors.Is(err, errTruncated) {
		// Changes can't be tracked past the limit. Say so in the record; keep the last snapshot.
		_, rerr := s.rec.Record(id, audit.Event{Type: "incomplete", Reason: err.Error()})
		return rerr
	}
	if err != nil {
		log.Printf("snapshot %s: %v", id, err)
		why := "the file list could not be read after the last change"
		if execSeq > 0 {
			why = fmt.Sprintf("the file list could not be read after event %d", execSeq)
		}
		if _, rerr := s.rec.Record(id, audit.Event{Type: "incomplete", Reason: why + ": later file changes cannot be ordered against checks"}); rerr != nil {
			return rerr
		}
		return fmt.Errorf("%w: %v", errSnapshot, err)
	}
	s.mu.Lock()
	prev, prevAt := s.snap[id], s.snapAt[id]
	s.mu.Unlock()
	var evs []audit.Event
	// A change found now happened after the previous snapshot, whatever its mtime says:
	// clamping stops an agent from backdating an edit (touch -d) to hide it before a check.
	at := func(mt float64) time.Time {
		sec, frac := math.Modf(mt)
		t := time.Unix(int64(sec), int64(frac*1e9)).UTC()
		if t.Before(prevAt) {
			return prevAt
		}
		return t
	}
	for p, fi := range cur {
		old, ok := prev[p]
		switch {
		case !ok:
			evs = append(evs, audit.Event{Type: "file", Path: p, Change: "created", Size: fi.Size, Time: at(fi.MTime), ExecSeq: execSeq})
		case old != fi:
			evs = append(evs, audit.Event{Type: "file", Path: p, Change: "modified", Size: fi.Size, Time: at(fi.MTime), ExecSeq: execSeq})
		}
	}
	for p := range prev {
		if _, ok := cur[p]; !ok {
			evs = append(evs, audit.Event{Type: "file", Path: p, Change: "deleted", Time: time.Now().UTC(), ExecSeq: execSeq})
		}
	}
	sort.Slice(evs, func(i, j int) bool { return evs[i].Path < evs[j].Path })
	if len(evs) > 0 {
		if _, err := s.rec.Record(id, evs...); err != nil {
			log.Printf("file events %s: %v", id, err)
			return err
		}
	}
	s.mu.Lock()
	s.snap[id], s.snapAt[id] = cur, taken
	s.mu.Unlock()
	return nil
}

// revoke is the kill switch: cut the sandbox's network and credentials first (the
// measured containment time), then force-delete its pod. It is recorded in the audit log.
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	pod, ok := s.pod(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	start := time.Now()
	s.mu.Lock()
	ip := s.ips[id]
	s.mu.Unlock()
	closed := 0
	if ip != "" {
		n, err := s.egress.Revoke(r.Context(), ip)
		if err != nil {
			fail(w, http.StatusBadGateway, err)
			return
		}
		closed = n
	}
	netMs := time.Since(start).Milliseconds()
	killErr := s.kube.Kill(r.Context(), pod)
	if killErr == nil {
		killErr = s.kube.Release(r.Context(), id)
	}
	killMs := time.Since(start).Milliseconds()
	netErr := s.recordNetwork(id)
	ev := audit.Event{Type: "revoke", Time: start.UTC(), DurationMs: netMs, RevokeKillMs: killMs, Closed: closed}
	if killErr != nil {
		// The network is cut, but the pod may still run. Keep the sandbox so revoke can be
		// retried, and refuse everything else on it.
		log.Printf("revoke %s: %v", id, killErr)
		ev.RevokeKillMs, ev.Reason = 0, "kill not confirmed"
		s.mu.Lock()
		s.revoked[id] = true
		s.mu.Unlock()
		s.rec.Record(id, ev)
		reply(w, http.StatusBadGateway, map[string]any{"error": "network and credentials cut, but the sandbox was not confirmed killed: retry revoke",
			"network_cut_ms": netMs, "connections_closed": closed})
		return
	}
	s.close(id)
	if _, err := s.rec.Record(id, closing(netErr, ev)...); err != nil || (netErr != nil && !errors.Is(netErr, errNetUnread)) {
		fail(w, http.StatusInternalServerError, fmt.Errorf("sandbox revoked and killed, but %w", errAudit))
		return
	}
	reply(w, http.StatusOK, map[string]any{"network_cut_ms": netMs, "killed_ms": killMs, "connections_closed": closed})
}

// watchEgress re-registers every live sandbox when the proxy restarts (it keeps policies
// in memory). Until then those sandboxes have no egress at all: the failure is closed.
func (s *Server) watchEgress(every time.Duration) {
	known := ""
	for range time.Tick(every) {
		boot, err := s.egress.Boot(context.Background())
		if err != nil || boot == known {
			continue
		}
		if known == "" {
			known = boot
			continue
		}
		known = boot
		s.mu.Lock()
		type reg struct {
			id, ip string
			p      EgressPolicy
		}
		var regs []reg
		for id, p := range s.pols {
			regs = append(regs, reg{id, s.ips[id], p})
		}
		s.mu.Unlock()
		s.nmu.Lock()
		for _, r := range regs {
			s.mu.Lock()
			_, open := s.smu[r.id]
			s.mu.Unlock()
			if !open { // closed since the list was taken: its record is final
				continue
			}
			_, err := s.egress.Register(context.Background(), r.ip, r.p)
			if c := s.netCur[r.id]; c.Boot == "" {
				// A proxy that doesn't name its run: the new one numbers events from 1.
				// (Otherwise recordNetwork sees the restart and records the possible loss.)
				s.netCur[r.id] = NetCursor{}
			}
			reason := "egress proxy restarted; policy re-registered"
			if err != nil {
				reason = "egress proxy restarted; re-registration failed: " + err.Error()
			}
			s.rec.Record(r.id, audit.Event{Type: "egress_resync", Reason: reason})
		}
		s.nmu.Unlock()
		log.Printf("egress proxy restarted (boot %s): re-registered %d sandbox(es)", boot, len(regs))
	}
}

// errNetUnread means the proxy's events could not be read. The cursor stays where it was,
// so the next read that works catches up without repeats; until then no receipt is VERIFIED.
var errNetUnread = errors.New("egress proxy events could not be read")

// recordNetwork pulls the sandbox's new connection events from the proxy into its audit log.
// The cursor moves only once the events are written. It returns audit write errors, or
// errNetUnread when the proxy can't be read. Only open sessions are read: a closed session's
// network record is final at its last drain, whatever the proxy says later.
func (s *Server) recordNetwork(id string) error {
	if !s.egress.Enabled() {
		return nil
	}
	s.nmu.Lock()
	defer s.nmu.Unlock()
	s.mu.Lock()
	_, open := s.smu[id]
	s.mu.Unlock()
	if !open {
		return nil
	}
	evs, cur, gaps, err := s.egress.Events(context.Background(), id, s.netCur[id])
	if err != nil {
		log.Printf("egress events %s: %v", id, err)
		return fmt.Errorf("%w: %v", errNetUnread, err)
	}
	// A gap goes in the same write as the events after it: the receipt is then incomplete.
	for i := len(gaps) - 1; i >= 0; i-- {
		evs = append([]audit.Event{{Type: "incomplete", Reason: gaps[i]}}, evs...)
	}
	if len(evs) > 0 {
		if _, err := s.rec.Record(id, evs...); err != nil {
			log.Printf("network events %s: %v", id, err)
			return err
		}
	}
	s.netCur[id] = cur
	return nil
}

// policy proposes an allowlist from what the sandbox tried to reach (Learning mode).
func (s *Server) policy(w http.ResponseWriter, r *http.Request) {
	s.recordNetwork(r.PathValue("id"))
	evs, err := audit.Read(s.rec.Path(r.PathValue("id")))
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	reply(w, http.StatusOK, learn.Propose(evs))
}

// build makes the receipt from the log as it is now. Evidence known to be missing but not
// in the log yet (writes that failed, proxy events that could not be read) is added to this
// receipt only, never written: it is never VERIFIED, and a later receipt is once the evidence
// is in. The returned events include those notes, after the log's own.
func (s *Server) build(id, claim string) (receipt.Receipt, []audit.Event, error) {
	netErr := s.recordNetwork(id)
	if netErr != nil && !errors.Is(netErr, errNetUnread) {
		return receipt.Receipt{}, nil, errAudit
	}

	evs, pending, err := s.rec.ReadPending(id)
	if err != nil {
		return receipt.Receipt{}, nil, err
	}
	n := len(evs)
	if pending > 0 {
		evs = append(evs, audit.Event{Type: audit.GapType, Size: int64(pending)})
	}
	if netErr != nil {
		evs = append(evs, audit.Event{Type: "incomplete", Reason: "the egress proxy's connection events could not be read; none since the last successful read are recorded yet"})
	}
	rc := receipt.Build(evs, claim)
	rc.Events = n
	if s.public != "" {
		rc.ReplayURL = s.public + "/sandboxes/" + id + "/replay"
	}
	return rc, evs, nil
}

// receipt works after destroy too: it reads the sandbox's audit log, not the pod.
// format: json (default), text, markdown, signed (a DSSE envelope), or bundle (the JSON
// and its text, from one read of the log, so the two always agree).
func (s *Server) receipt(w http.ResponseWriter, r *http.Request) {
	rc, _, err := s.build(r.PathValue("id"), r.URL.Query().Get("claim"))
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, fs.ErrNotExist) {
			code = http.StatusNotFound
		}
		fail(w, code, err)
		return
	}
	s.sendReceipt(w, r.URL.Query().Get("format"), rc)
}

func (s *Server) sendReceipt(w http.ResponseWriter, format string, rc receipt.Receipt) {
	switch format {
	case "text", "markdown":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if format == "text" {
			w.Write([]byte(rc.Text()))
		} else {
			w.Write([]byte(rc.Markdown()))
		}
	case "bundle":
		reply(w, http.StatusOK, map[string]any{"receipt": rc, "text": rc.Text()})
	case "signed":
		env, err := receipt.Sign(rc, s.signer)
		if err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		if s.ship != nil {
			b, _ := json.Marshal(env)
			s.ship.Receipt(rc.Sandbox, b)
		}
		reply(w, http.StatusOK, env)
	default:
		reply(w, http.StatusOK, rc)
	}
}

func (s *Server) replay(w http.ResponseWriter, r *http.Request) {
	_, evs, err := s.build(r.PathValue("id"), r.URL.Query().Get("claim"))
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	replay.Render(w, evs, r.URL.Query().Get("claim"))
}

// Manifest is the customer's acceptance manifest: the checks that decide the verdict,
// run by Cubicle (not the agent) in Workdir against the final tree.
type Manifest struct {
	Version int             `json:"version"`
	Workdir string          `json:"workdir"`
	Checks  []ManifestCheck `json:"checks"`
}

type ManifestCheck struct {
	Name string `json:"name"`
	Run  string `json:"run"`
}

// checkOpts says how runChecks runs a manifest.
type checkOpts struct {
	command  func(workdir, run string) string
	perCheck time.Duration // 0: only the caller's deadline
	// strict: a check that can't be run (transport error, the run's deadline) stops the run
	// instead of counting as exit -1; a check over perCheck counts as exit 124.
	strict bool
}

// runChecks runs the manifest's checks in order, as Cubicle, and records each one with the
// file changes it made. On a record it can't keep, it returns the HTTP status and error.
func (s *Server) runChecks(ctx context.Context, id, pod string, m Manifest, o checkOpts) ([]audit.CheckResult, int, error) {
	var results []audit.CheckResult
	for _, c := range m.Checks {
		cmd := o.command(m.Workdir, c.Run)
		cctx, cancel := ctx, context.CancelFunc(func() {})
		if o.perCheck > 0 {
			cctx, cancel = context.WithTimeout(ctx, o.perCheck)
		}
		t0 := time.Now().UTC()
		res, err := s.kube.Exec(cctx, pod, cmd)
		timedOut := ctx.Err() == nil && cctx.Err() == context.DeadlineExceeded
		cancel()
		code := res.ExitCode
		switch {
		case o.strict && timedOut:
			code = 124
		case o.strict && (err != nil || ctx.Err() != nil):
			log.Printf("check %s/%q: %v (%v)", id, c.Name, err, ctx.Err())
			return nil, http.StatusBadGateway, fmt.Errorf("check %q could not be run; the run is incomplete", c.Name)
		case err != nil:
			code = -1
		}
		evs, err := s.rec.Record(id, audit.Event{Type: "exec", Actor: "cubicle", Name: c.Name, Time: t0, Command: cmd,
			ExitCode: &code, DurationMs: res.Millis, StdoutBytes: len(res.Stdout), StderrBytes: len(res.Stderr)})
		if err != nil {
			return nil, http.StatusInternalServerError, errAudit
		}
		if err := s.recordFileChanges(ctx, id, pod, evs[0].Seq); err != nil {
			return nil, http.StatusBadGateway, errors.New("could not record file changes during acceptance")
		}
		results = append(results, audit.CheckResult{Name: c.Name, Command: c.Run, ExitCode: code})
	}
	return results, 0, nil
}

// checkCommand runs one acceptance check in workdir. Every command of the check depends
// on the directory change, not just the first ("cd X && a; b" would run b anywhere).
func checkCommand(workdir, run string) string {
	return "cd " + shellQuote(workdir) + " || exit 97; " + run
}

var hex64RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// treeDigest prints the digest of the files under $1. A pipeline's status is its last
// command's, so each stage reports its own failure on fd 3 and any report fails the whole
// measurement: a listing or read that failed must not hash as a smaller (or empty) tree.
// The digest is the same as the plain pipeline's when every stage succeeds.
const treeDigest = `cd "$1" || exit 1
out=$( { { find . -type f ! -path '*/__pycache__/*' ! -name '*.pyc' ! -path '*/.pytest_cache/*' -print0 || echo "listing failed" >&3; } |
	{ LC_ALL=C sort -z || echo "sorting failed" >&3; } |
	{ xargs -0 -r sha256sum || echo "reading files failed" >&3; } |
	{ sha256sum || echo "digest failed" >&3; }; } 3>&1 ) || exit 1
case $out in *failed*) printf '%s\n' "$out" >&2; exit 1 ;; esac
printf '%s\n' "${out%% *}"`

func (s *Server) accept(w http.ResponseWriter, r *http.Request) {
	pod, ok := s.pod(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	var m Manifest
	if err != nil || json.Unmarshal(raw, &m) != nil || m.Version < 1 || m.Workdir == "" || len(m.Checks) == 0 {
		reply(w, http.StatusBadRequest, map[string]string{"error": `manifest must be {"version": N, "workdir": "/path", "checks": [{"name", "run"}]}`})
		return
	}
	sum := sha256.Sum256(raw)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	// Anything the agent left unrecorded must be in the log before the checks run.
	if err := s.recordFileChanges(ctx, id, pod, 0); err != nil {
		fail(w, http.StatusBadGateway, errors.New("could not record the sandbox's files before acceptance; no checks ran"))
		return
	}
	start := time.Now().UTC()
	digest := func() (string, error) {
		res, err := s.kube.ExecArgs(ctx, pod, "sh", "-c", treeDigest, "_", m.Workdir)
		if err == nil && res.ExitCode != 0 {
			err = fmt.Errorf("exit %d", res.ExitCode)
		}
		if err != nil {
			return "", err
		}
		d := strings.TrimSpace(res.Stdout)
		if !hex64RE.MatchString(d) {
			return "", errors.New("unexpected digest output")
		}
		return d, nil
	}
	tree, err := digest()
	if err != nil {
		log.Printf("accept %s: tree digest: %v", id, err)
		fail(w, http.StatusBadGateway, errors.New("could not measure the work tree; no checks ran"))
		return
	}
	results, code, err := s.runChecks(ctx, id, pod, m, checkOpts{command: checkCommand})
	if err != nil {
		fail(w, code, err)
		return
	}
	if err := s.recordNetwork(id); err != nil && !errors.Is(err, errNetUnread) { // unread: the receipt below says so
		fail(w, http.StatusInternalServerError, errAudit)
		return
	}
	after, aerr := digest()
	if aerr != nil {
		log.Printf("accept %s: tree digest after checks: %v", id, aerr)
	}
	// Recorded either way: without the second digest the receipt says the tree was not
	// measured and is never VERIFIED.
	if _, err := s.rec.Record(id, audit.Event{Type: "acceptance", Time: start, Manifest: hex.EncodeToString(sum[:]), Version: m.Version,
		Tree: tree, TreeAfter: after, Results: results}); err != nil {
		fail(w, http.StatusInternalServerError, errAudit)
		return
	}
	if aerr != nil {
		fail(w, http.StatusBadGateway, errors.New("could not measure the work tree after the checks; the receipt is not verified"))
		return
	}
	rc, _, err := s.build(id, r.URL.Query().Get("claim"))
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	s.sendReceipt(w, r.URL.Query().Get("format"), rc)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
