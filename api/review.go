package main

// The review profile: a separate, loopback-only API instance that runs the reviewer's
// approved checks on an exact Git snapshot and returns a signed receipt bound to it.
// It shares nothing with agent sessions: the normal routes are off, the reviewer has a
// credential of its own, and the policy is pinned by the operator.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
	"github.com/cubicle-agent-computer/cubicle/api/reviewcheck"
)

// Pilot limits (Spec C). The file limits are binding.PilotLimits.
const (
	reviewMaxBody     = 8 << 20
	reviewMaxManifest = 64 << 10
	reviewWorkdir     = "/workspace"
	reviewIDPrefix    = "rev-"
)

type reviewProfile struct {
	token        string
	manifestSHA  string        // the operator-pinned sha256 of the approved manifest bytes
	slot         chan struct{} // one review at a time
	checkTimeout time.Duration
	totalTimeout time.Duration
	cleanup      time.Duration
}

// reviewProfileFromEnv turns the review profile on when CUBICLE_REVIEW_TOKEN is set, and
// refuses any setting that would weaken it. It returns nil when the profile is off.
func reviewProfileFromEnv(getenv func(string) string, addr, apiKey string) (*reviewProfile, error) {
	token := getenv("CUBICLE_REVIEW_TOKEN")
	if token == "" {
		return nil, nil
	}
	pin := getenv("CUBICLE_REVIEW_MANIFEST_SHA256")
	switch {
	case len(token) < 32:
		return nil, errors.New("CUBICLE_REVIEW_TOKEN must be at least 32 characters")
	case token == apiKey:
		return nil, errors.New("CUBICLE_REVIEW_TOKEN must differ from CUBICLE_API_KEY")
	case len(apiKey) < 16 || apiKey == "demo-key":
		return nil, errors.New("the review profile needs a real CUBICLE_API_KEY (16+ characters, not the demo key)")
	case !hex64RE.MatchString(pin):
		return nil, errors.New("CUBICLE_REVIEW_MANIFEST_SHA256 must be the approved manifest's sha256 (64 lowercase hex)")
	case getenv("CUBICLE_BACKEND") != "docker":
		return nil, errors.New("the review profile runs on the Docker backend only (CUBICLE_BACKEND=docker)")
	case getenv("CUBICLE_DOCKER_NETWORK") != "" || getenv("CUBICLE_EGRESS_URL") != "":
		return nil, errors.New("the review profile gives sandboxes no network: unset CUBICLE_DOCKER_NETWORK and CUBICLE_EGRESS_URL")
	case !strings.Contains(getenv("CUBICLE_DOCKER_IMAGE"), "@sha256:"):
		return nil, errors.New("the review profile needs CUBICLE_DOCKER_IMAGE pinned by digest (image@sha256:...)")
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("CUBICLE_ADDR: %w", err)
	}
	if ip, err := netip.ParseAddr(host); host != "localhost" && (err != nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("the review profile listens on loopback only, not %q", host)
	}
	return &reviewProfile{token: token, manifestSHA: pin, slot: make(chan struct{}, 1),
		checkTimeout: 90 * time.Second, totalTimeout: 10 * time.Minute, cleanup: time.Minute}, nil
}

func (s *Server) reviewRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /reviews", s.reviewHandler)
}

type reviewRequest struct {
	Subject     json.RawMessage `json:"subject"`
	ManifestB64 string          `json:"manifest_b64"`
	Files       []reviewFile    `json:"files"`
}

type reviewFile struct {
	Path    string `json:"path"`
	DataB64 string `json:"data_b64"`
}

// reviewError is a failure with the HTTP status the client gets. msg is a fixed text:
// credentials, source and raw backend errors are never echoed.
type reviewError struct {
	code int
	msg  string
}

func (e *reviewError) Error() string { return e.msg }

func rerr(code int, format string, a ...any) error {
	return &reviewError{code, fmt.Sprintf(format, a...)}
}

// validReview is a request that passed every check that needs no compute.
type validReview struct {
	subject     binding.Subject
	manifest    Manifest
	manifestSHA string
	files       []binding.File
}

func (s *Server) reviewHandler(w http.ResponseWriter, r *http.Request) {
	tok := r.Header.Get("X-Review-Token")
	if tok == "" {
		fail(w, http.StatusUnauthorized, errors.New("X-Review-Token is required"))
		return
	}
	if subtle.ConstantTimeCompare([]byte(tok), []byte(s.review.token)) != 1 {
		fail(w, http.StatusForbidden, errors.New("not a reviewer credential"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, reviewMaxBody))
	if err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			fail(w, http.StatusRequestEntityTooLarge, fmt.Errorf("request over %d bytes", reviewMaxBody))
		} else {
			fail(w, http.StatusBadRequest, errors.New("could not read the request"))
		}
		return
	}
	v, err := s.validateReview(body)
	if err == nil {
		select {
		case s.review.slot <- struct{}{}:
			defer func() { <-s.review.slot }()
		default:
			err = rerr(http.StatusTooManyRequests, "a review is already running; retry later")
		}
	}
	var env receipt.Envelope
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), s.review.totalTimeout)
		env, err = s.runReview(ctx, v)
		cancel()
	}
	if err != nil {
		var re *reviewError
		if !errors.As(err, &re) {
			log.Printf("review: %v", err)
			re = &reviewError{http.StatusInternalServerError, "the review could not be completed"}
		}
		fail(w, re.code, re)
		return
	}
	reply(w, http.StatusOK, env)
}

// validateReview checks the request before any resource exists: strict JSON, the pinned
// policy, safe files, and the content digest recomputed on the host.
func (s *Server) validateReview(body []byte) (validReview, error) {
	var req reviewRequest
	if err := reviewcheck.StrictDecode(body, &req); err != nil {
		return validReview{}, rerr(http.StatusBadRequest, "request: %v", err)
	}
	if len(req.Subject) == 0 || req.ManifestB64 == "" || len(req.Files) == 0 {
		return validReview{}, rerr(http.StatusBadRequest, "request needs subject, manifest_b64 and files")
	}
	subject, err := binding.ParseSubject(req.Subject)
	if err != nil {
		return validReview{}, rerr(http.StatusBadRequest, "%v", err)
	}
	if base64.StdEncoding.DecodedLen(len(req.ManifestB64)) > reviewMaxManifest+2 {
		return validReview{}, rerr(http.StatusRequestEntityTooLarge, "manifest over %d bytes", reviewMaxManifest)
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(req.ManifestB64)
	if err != nil {
		return validReview{}, rerr(http.StatusBadRequest, "manifest_b64 is not valid base64")
	}
	if len(raw) > reviewMaxManifest {
		return validReview{}, rerr(http.StatusRequestEntityTooLarge, "manifest over %d bytes", reviewMaxManifest)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != s.review.manifestSHA {
		return validReview{}, rerr(http.StatusConflict, "the manifest is not the approved policy (sha256 differs from the pinned digest)")
	}
	m, err := parseReviewManifest(raw)
	if err != nil {
		return validReview{}, rerr(http.StatusBadRequest, "approved manifest: %v", err)
	}
	files := make([]binding.File, len(req.Files))
	for i, f := range req.Files {
		data, err := base64.StdEncoding.Strict().DecodeString(f.DataB64)
		if err != nil {
			return validReview{}, rerr(http.StatusBadRequest, "files[%d]: data_b64 is not valid base64", i)
		}
		files[i] = binding.File{Path: f.Path, Data: data}
	}
	if err := binding.CheckFiles(files, binding.PilotLimits); err != nil {
		return validReview{}, rerr(http.StatusBadRequest, "files: %v", err)
	}
	d, err := binding.FilesDigest(files)
	if err != nil {
		return validReview{}, rerr(http.StatusBadRequest, "files: %v", err)
	}
	if d != subject.FilesSHA256 {
		return validReview{}, rerr(http.StatusConflict, "the files don't match the subject's files_sha256")
	}
	return validReview{subject: subject, manifest: m, manifestSHA: s.review.manifestSHA, files: files}, nil
}

// parseReviewManifest is the accept manifest, strictly: no unknown or duplicate fields, the
// review work directory, and unique, non-empty checks.
// The verifier parses it with the same function, so the two can't disagree.
func parseReviewManifest(raw []byte) (Manifest, error) {
	p, err := reviewcheck.ParsePolicy(raw)
	if err != nil {
		return Manifest{}, err
	}
	if p.Workdir != reviewWorkdir {
		return Manifest{}, fmt.Errorf("workdir must be %q", reviewWorkdir)
	}
	m := Manifest{Version: p.Version, Workdir: p.Workdir}
	for _, c := range p.Checks {
		m.Checks = append(m.Checks, ManifestCheck{Name: c.Name, Run: c.Run})
	}
	return m, nil
}

// reviewCommand runs one check with its output discarded: nothing a check prints is kept
// in memory or in the record, so there is nothing to truncate.
func reviewCommand(workdir, run string) string {
	return "exec >/dev/null 2>&1; " + checkCommand(workdir, run)
}

// runReview is the lifecycle: provision, import, measure, run, measure, record, release,
// sign. The sandbox is released exactly once on every path, with its own deadline.
func (s *Server) runReview(ctx context.Context, v validReview) (receipt.Envelope, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return receipt.Envelope{}, err
	}
	id := reviewIDPrefix + hex.EncodeToString(b)
	var once sync.Once
	var relErr error
	release := func() error {
		once.Do(func() {
			cctx, cancel := context.WithTimeout(context.Background(), s.review.cleanup)
			defer cancel()
			relErr = s.kube.Release(cctx, id)
			s.mu.Lock()
			delete(s.snap, id)
			delete(s.smu, id)
			delete(s.snapAt, id)
			s.mu.Unlock()
		})
		return relErr
	}
	defer release()
	start := time.Now().UTC()
	pod, err := s.kube.Claim(ctx, id)
	if err != nil {
		log.Printf("review %s: claim: %v", id, err)
		return receipt.Envelope{}, rerr(http.StatusBadGateway, "could not start a review sandbox")
	}
	if err := s.kube.WaitIsolated(ctx, pod); err != nil {
		log.Printf("review %s: isolation: %v", id, err)
		return receipt.Envelope{}, rerr(http.StatusBadGateway, "the review sandbox is not isolated; no code ran")
	}
	measure := func() (string, error) {
		argv := binding.GuestCommand(reviewWorkdir)
		res, err := s.kube.ExecArgs(ctx, pod, argv...)
		if err != nil {
			return "", err
		}
		return binding.ParseGuest(res.ExitCode, res.Stdout, res.Stderr)
	}
	empty, _ := binding.DigestEntries(nil)
	if d, err := measure(); err != nil || d != empty {
		log.Printf("review %s: work dir before import: %s %v", id, d, err)
		return receipt.Envelope{}, rerr(http.StatusBadGateway, "the review sandbox's work directory is not empty; no code ran")
	}
	for _, f := range v.files {
		res, err := s.kube.WriteFile(ctx, pod, reviewWorkdir+"/"+f.Path, bytes.NewReader(f.Data))
		if err != nil || res.ExitCode != 0 {
			log.Printf("review %s: import %q: exit %d %v", id, f.Path, res.ExitCode, err)
			return receipt.Envelope{}, rerr(http.StatusBadGateway, "could not import the snapshot; no code ran")
		}
	}
	// Measured inside the guest by the second implementation, before any project code runs.
	tree, err := measure()
	if err != nil {
		log.Printf("review %s: measure after import: %v", id, err)
		return receipt.Envelope{}, rerr(http.StatusBadGateway, "could not measure the imported snapshot; no code ran")
	}
	if tree != v.subject.FilesSHA256 {
		log.Printf("review %s: guest digest %s, expected %s", id, tree, v.subject.FilesSHA256)
		return receipt.Envelope{}, rerr(http.StatusBadGateway, "the sandbox's copy doesn't match the snapshot; no code ran")
	}
	// The baseline is the imported snapshot: imported files are not edits.
	base, err := s.kube.Snapshot(ctx, pod)
	if err != nil {
		log.Printf("review %s: baseline snapshot: %v", id, err)
		return receipt.Envelope{}, rerr(http.StatusBadGateway, "could not take the baseline file list; no code ran")
	}
	subject := v.subject
	if _, err := s.rec.Record(id,
		audit.Event{Type: "session_start", Time: start, Mode: "none"},
		audit.Event{Type: "import", Actor: "cubicle", Size: int64(len(v.files)), Tree: tree, Subject: &subject},
	); err != nil {
		return receipt.Envelope{}, rerr(http.StatusInternalServerError, "%v", errAudit)
	}
	s.mu.Lock()
	s.snap[id], s.smu[id], s.snapAt[id] = base, &sync.Mutex{}, time.Now().UTC()
	s.mu.Unlock()

	at := time.Now().UTC()
	results, code, err := s.runChecks(ctx, id, pod, v.manifest, checkOpts{command: reviewCommand, perCheck: s.review.checkTimeout, strict: true})
	if err != nil {
		return receipt.Envelope{}, rerr(code, "%v", err)
	}
	after, aerr := measure()
	if aerr != nil {
		log.Printf("review %s: measure after checks: %v", id, aerr)
	}
	if _, err := s.rec.Record(id, audit.Event{Type: "acceptance", Time: at, Manifest: v.manifestSHA, Version: v.manifest.Version,
		Tree: tree, TreeAfter: after, Results: results, Subject: &subject}); err != nil {
		return receipt.Envelope{}, rerr(http.StatusInternalServerError, "%v", errAudit)
	}
	if aerr != nil {
		return receipt.Envelope{}, rerr(http.StatusBadGateway, "could not measure the work tree after the checks; the run is incomplete")
	}
	rc, _, err := s.build(id, "")
	if err != nil {
		return receipt.Envelope{}, rerr(http.StatusInternalServerError, "the review's audit log could not be read back")
	}
	if err := release(); err != nil {
		log.Printf("review %s: release: %v", id, err)
		return receipt.Envelope{}, rerr(http.StatusInternalServerError, "the review sandbox could not be removed; no result is returned")
	}
	env, err := receipt.Sign(rc, s.signer)
	if err != nil {
		log.Printf("review %s: sign: %v", id, err)
		return receipt.Envelope{}, rerr(http.StatusInternalServerError, "the receipt could not be signed")
	}
	if s.ship != nil {
		b, _ := json.Marshal(env)
		s.ship.Receipt(rc.Sandbox, b)
	}
	return env, nil
}
