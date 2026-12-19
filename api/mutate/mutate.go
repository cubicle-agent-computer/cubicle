// Package mutate measures how strong the approved checks are on exactly the lines a change
// touched, and signs the result. It plants one small, plausible bug at a time in a changed
// Python line (a flipped comparison, an off-by-one constant, a dropped guard, a negated
// condition, return None), runs the approved checks on a fresh copy of the commit in a
// sandbox with no network, and records whether any check noticed. A bug that survives is
// shown as the exact line the checks would accept: it says which test is missing.
package mutate

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
	"github.com/cubicle-agent-computer/cubicle/api/reviewcheck"
)

//go:embed engine.py
var engine string

const (
	PayloadType  = "application/vnd.cubicle.mutation+json"
	Format       = "cubicle.mutation/v1"
	EngineFormat = "cubicle-mutate-engine/v1"
	// MaxProof bounds the envelope read before verification.
	MaxProof   = 4 << 20
	maxReport  = 8 << 20
	maxDiff    = 16 << 20
	maxTargets = 1000
)

// Mutant is one planted bug and what the checks did about it.
type Mutant struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	Op       string `json:"op"`
	Original string `json:"original"`
	Mutated  string `json:"mutated"`
	Outcome  string `json:"outcome"`   // killed or survived
	KilledBy string `json:"killed_by"` // the first check that noticed
	How      string `json:"how"`       // "exit N" or "timeout"
	// Reverts: the mutant is a line the change removed. If it survives, the checks pass
	// with this part of the change undone: they do not test it.
	Reverts bool `json:"reverts"`
}

// Statement is the signed mutation proof.
type Statement struct {
	Format    string           `json:"format"`
	SigAlgs   []string         `json:"sig_algs"`
	Subject   binding.Subject  `json:"subject"`  // the head, as in a review proof
	Base      string           `json:"base"`     // the commit the change is measured against
	Manifest  string           `json:"manifest"` // sha256 of the approved policy
	Image     string           `json:"image"`    // the sandbox image, pinned by digest
	Targets   map[string][]int `json:"targets"`  // changed lines per Python file
	Mutants   []Mutant         `json:"mutants"`
	Truncated bool             `json:"truncated"` // more mutants than the limit
	Killed    int              `json:"killed"`
	Survived  int              `json:"survived"`
	CreatedAt time.Time        `json:"created_at"`
}

// Score is killed / total, or 0 for no mutants.
func (s Statement) Score() float64 {
	if n := s.Killed + s.Survived; n > 0 {
		return float64(s.Killed) / float64(n)
	}
	return 0
}

// Git runs read-only git commands on a reviewer-controlled object store, with the same
// clean environment as the binding exporter: no config, filters, external diff or network.
func git(ctx context.Context, dir string, max int64, args ...string) ([]byte, error) {
	argv := append([]string{"--no-replace-objects", "-c", "protocol.allow=never", "-c", "core.quotePath=false", "--git-dir", dir}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "HOME=/nonexistent"}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &limited{w: &out, n: max}, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("git %s: %v %s", args[0], err, msg)
	}
	return out.Bytes(), nil
}

type limited struct {
	w io.Writer
	n int64
}

func (l *limited) Write(p []byte) (int, error) {
	if int64(len(p)) > l.n {
		return 0, errors.New("output too large")
	}
	l.n -= int64(len(p))
	return l.w.Write(p)
}

var hunkRE = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// Diff is what a change did to Python files: the lines it added or changed (1-based, in
// head) and the text of the lines it removed.
type Diff struct {
	Targets map[string][]int
	Removed map[string][]string
}

// ChangedLines reads the change from base to head from Git objects. Deleted lines have
// nothing left to mutate, but a mutant equal to one is a revert.
func ChangedLines(ctx context.Context, gitDir, base, head string) (Diff, error) {
	for _, id := range []string{base, head} {
		if err := binding.ValidObjectID(id); err != nil {
			return Diff{}, err
		}
	}
	diff, err := git(ctx, gitDir, maxDiff, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames",
		"--src-prefix=a/", "--dst-prefix=b/", "-U0", base+"^{commit}", head+"^{commit}", "--")
	if err != nil {
		return Diff{}, err
	}
	return parseDiff(string(diff))
}

// headerPath drops the tab Git writes after a "---"/"+++" path that contains a space.
// A path with a tab of its own is quoted, and quoted paths are refused.
func headerPath(p string) string {
	if i := strings.IndexByte(p, '\t'); i >= 0 {
		return p[:i]
	}
	return p
}

// parseDiff reads unified diff output with no context lines. Inside a hunk it counts lines
// from the header, so file text that looks like a header is never taken for one.
func parseDiff(diff string) (Diff, error) {
	d := Diff{Targets: map[string][]int{}, Removed: map[string][]string{}}
	path, from, oldLeft, newLeft, total := "", "", 0, 0, 0
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case oldLeft > 0 && strings.HasPrefix(l, "-"):
			oldLeft--
			if path != "" && len(d.Removed[path]) < maxTargets {
				d.Removed[path] = append(d.Removed[path], l[1:])
			}
		case newLeft > 0 && strings.HasPrefix(l, "+"):
			newLeft--
		case strings.HasPrefix(l, `\`): // "\ No newline at end of file"
		case oldLeft > 0 || newLeft > 0:
			return Diff{}, fmt.Errorf("unexpected line inside a hunk: %q", l)
		case strings.HasPrefix(l, "--- "):
			from = headerPath(strings.TrimPrefix(l, "--- "))
		case strings.HasPrefix(l, "+++ "):
			path = ""
			switch p := headerPath(strings.TrimPrefix(l, "+++ ")); {
			case strings.HasPrefix(p, `"`) || strings.HasPrefix(from, `"`):
				return Diff{}, fmt.Errorf("unsupported path %s", p)
			case p != "/dev/null" && strings.HasPrefix(p, "b/") && strings.HasSuffix(p, ".py"):
				path = p[2:]
			}
		case strings.HasPrefix(l, "@@ "):
			m := hunkRE.FindStringSubmatch(l)
			if m == nil {
				return Diff{}, fmt.Errorf("unexpected hunk header %q", l)
			}
			oldLeft, newLeft = 1, 1
			if m[1] != "" {
				oldLeft, _ = strconv.Atoi(m[1])
			}
			start, _ := strconv.Atoi(m[2])
			if m[3] != "" {
				newLeft, _ = strconv.Atoi(m[3])
			}
			if path == "" {
				continue
			}
			for i := 0; i < newLeft; i++ {
				d.Targets[path] = append(d.Targets[path], start+i)
			}
			if total += newLeft; total > maxTargets {
				return Diff{}, fmt.Errorf("more than %d changed Python lines", maxTargets)
			}
		}
	}
	if oldLeft > 0 || newLeft > 0 {
		return Diff{}, errors.New("the diff ended inside a hunk")
	}
	for p, ls := range d.Targets {
		if len(ls) == 0 {
			delete(d.Targets, p)
		}
	}
	return d, nil
}

// Options configure one run.
type Options struct {
	Image        string        // pinned by digest
	Runtime      string        // optional Docker runtime, e.g. runsc
	MaxMutants   int           // default 64
	CheckTimeout time.Duration // per check and mutant, default 60 s
	Timeout      time.Duration // whole run, default 15 min
}

var digestRE = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

type engineReport struct {
	Format        string   `json:"format"`
	Error         string   `json:"error"`
	Baseline      string   `json:"baseline"`
	BaselineCheck string   `json:"baseline_check"`
	Mutants       []Mutant `json:"mutants"`
	Truncated     bool     `json:"truncated"`
	Seconds       float64  `json:"seconds"`
}

// ErrBaseline means an approved check fails on the unmutated commit: there is nothing to
// measure until the checks pass.
var ErrBaseline = errors.New("an approved check fails without any mutation")

// Run plants the mutants for targets in a sandbox holding snap's files and runs the policy's
// checks on each. Nothing runs on the host but docker.
func Run(ctx context.Context, snap binding.Snapshot, targets map[string][]int, pol reviewcheck.Policy, o Options) (engineReport, error) {
	var rep engineReport
	if !digestRE.MatchString(o.Image) {
		return rep, errors.New("the sandbox image must be pinned by digest (image@sha256:...)")
	}
	if o.MaxMutants <= 0 {
		o.MaxMutants = 64
	}
	if o.CheckTimeout <= 0 {
		o.CheckTimeout = 60 * time.Second
	}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Minute
	}
	if pol.Workdir != "/workspace" {
		return rep, errors.New("the policy's workdir must be /workspace")
	}
	if err := binding.CheckFiles(snap.Files, binding.PilotLimits); err != nil {
		return rep, err
	}
	type file struct {
		Path string `json:"path"`
		B64  string `json:"b64"`
	}
	req := struct {
		Workdir      string                    `json:"workdir"`
		Checks       []reviewcheck.PolicyCheck `json:"checks"`
		Files        []file                    `json:"files"`
		Targets      map[string][]int          `json:"targets"`
		CheckTimeout int                       `json:"check_timeout_s"`
		MaxMutants   int                       `json:"max_mutants"`
	}{Workdir: pol.Workdir, Checks: pol.Checks, Targets: targets, CheckTimeout: int(o.CheckTimeout / time.Second), MaxMutants: o.MaxMutants}
	for _, f := range snap.Files {
		req.Files = append(req.Files, file{f.Path, base64.StdEncoding.EncodeToString(f.Data)})
	}
	in, err := json.Marshal(req)
	if err != nil {
		return rep, err
	}
	var id [8]byte
	rand.Read(id[:])
	name := "mut-" + hex.EncodeToString(id[:])
	args := []string{"run", "--rm", "-i", "--name", name, "--label", "cubicle.dev/managed=true",
		"--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--pids-limit", "512", "--memory", "1g", "--cpus", "2", "--user", "65534:65534",
		"--tmpfs", "/tmp:rw,nosuid,nodev,size=256m,mode=1777",
		"--tmpfs", pol.Workdir + ":rw,nosuid,nodev,exec,size=256m,mode=1777", "--workdir", pol.Workdir}
	if o.Runtime != "" {
		args = append(args, "--runtime", o.Runtime)
	}
	args = append(args, o.Image, "python3", "-I", "-B", "-S", "-c", engine)
	rctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	cmd := exec.CommandContext(rctx, "docker", args...)
	var out, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(in), &limited{w: &out, n: maxReport}, &limited{w: &stderr, n: 64 << 10}
	runErr := cmd.Run()
	// The client going away does not stop the container: remove it whatever happened.
	exec.Command("docker", "rm", "-f", name).Run()
	if rctx.Err() != nil {
		return rep, fmt.Errorf("the mutation run took longer than %s", o.Timeout)
	}
	if err := reviewcheck.StrictDecode(out.Bytes(), &rep); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		return rep, fmt.Errorf("the sandbox gave no usable report (%v): %s", runErr, msg)
	}
	if rep.Format != EngineFormat {
		return rep, errors.New("unexpected engine report format")
	}
	if rep.Error != "" {
		return rep, fmt.Errorf("the engine refused the request: %s", rep.Error)
	}
	if runErr != nil {
		return rep, fmt.Errorf("the sandbox exited: %v", runErr)
	}
	if rep.Baseline == "failed" {
		return rep, fmt.Errorf("%w: %s", ErrBaseline, rep.BaselineCheck)
	}
	if rep.Baseline != "passed" {
		return rep, errors.New("the engine did not run the baseline")
	}
	for _, m := range rep.Mutants {
		lines, ok := targets[m.Path]
		if !ok || !contains(lines, m.Line) || (m.Outcome != "killed" && m.Outcome != "survived") ||
			(m.Outcome == "killed") != (m.KilledBy != "") || m.Original == m.Mutated {
			return rep, errors.New("the engine reported a mutant outside the changed lines or without an outcome")
		}
	}
	return rep, nil
}

func contains(xs []int, x int) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// Build assembles the statement for a finished run.
func Build(subject binding.Subject, base string, policy []byte, image string, d Diff, rep engineReport, now time.Time) Statement {
	sum := sha256.Sum256(policy)
	st := Statement{Format: Format, SigAlgs: []string{receipt.Alg, receipt.AlgPQ}, Subject: subject, Base: base,
		Manifest: hex.EncodeToString(sum[:]), Image: image, Targets: d.Targets, Mutants: append([]Mutant{}, rep.Mutants...),
		Truncated: rep.Truncated, CreatedAt: now.UTC().Truncate(time.Second)}
	for i, m := range st.Mutants {
		st.Mutants[i].Reverts = false
		for _, r := range d.Removed[m.Path] {
			if r == m.Mutated {
				st.Mutants[i].Reverts = true
			}
		}
		if m.Outcome == "killed" {
			st.Killed++
		} else {
			st.Survived++
		}
	}
	return st
}

// Sign signs the statement with both receipt keys.
func Sign(st Statement, k receipt.Keys) (receipt.Envelope, error) {
	body, err := json.Marshal(st)
	if err != nil {
		return receipt.Envelope{}, err
	}
	return receipt.SignPayload(PayloadType, body, k)
}

// Verify checks a mutation proof against both pinned keys, then that it is for exactly the
// expected head, base and policy. The counts are recomputed from the listed mutants.
func Verify(proof []byte, pub receipt.PublicKeys, expected binding.Subject, base string, policy []byte) (Statement, error) {
	var st Statement
	if len(proof) > MaxProof {
		return st, fmt.Errorf("proof over %d bytes", MaxProof)
	}
	var env receipt.Envelope
	if err := reviewcheck.StrictDecode(proof, &env); err != nil {
		return st, fmt.Errorf("not an envelope: %w", err)
	}
	body, err := receipt.VerifyPayload(env, PayloadType, pub)
	if err != nil {
		return st, fmt.Errorf("%w: %v", ErrSignature, err)
	}
	if err := reviewcheck.StrictDecode(body, &st); err != nil {
		return st, fmt.Errorf("signed statement: %w", err)
	}
	if st.Format != Format || len(st.SigAlgs) != 2 || st.SigAlgs[0] != receipt.Alg || st.SigAlgs[1] != receipt.AlgPQ {
		return st, errors.New("not a " + Format + " statement signed with both algorithms")
	}
	sum := sha256.Sum256(policy)
	switch {
	case st.Subject != expected:
		return st, fmt.Errorf("%w: the proof is for %s (review %s), not %s (review %s)", ErrMismatch,
			st.Subject.Head, st.Subject.ReviewID, expected.Head, expected.ReviewID)
	case st.Base != base:
		return st, fmt.Errorf("%w: measured against base %s, not %s", ErrMismatch, st.Base, base)
	case st.Manifest != hex.EncodeToString(sum[:]):
		return st, fmt.Errorf("%w: made with another policy", ErrMismatch)
	}
	k, s := 0, 0
	for _, m := range st.Mutants {
		switch m.Outcome {
		case "killed":
			k++
		case "survived":
			s++
		default:
			return st, errors.New("a mutant has no outcome")
		}
	}
	if k != st.Killed || s != st.Survived {
		return st, errors.New("the counts do not match the listed mutants")
	}
	return st, nil
}

var (
	ErrSignature = errors.New("invalid signature")
	ErrMismatch  = errors.New("mismatch")
)

// Text renders the proof for a terminal: the score, then every surviving bug first.
func (s Statement) Text() string {
	var b strings.Builder
	n := s.Killed + s.Survived
	lines := 0
	for _, ls := range s.Targets {
		lines += len(ls)
	}
	fmt.Fprintf(&b, "Cubicle mutation proof · head %s · base %s · policy %s\n", short(s.Subject.Head), short(s.Base), short(s.Manifest))
	switch {
	case n == 0:
		fmt.Fprintf(&b, "No mutants: the %d changed Python line(s) have nothing this engine can change.\n", lines)
	default:
		fmt.Fprintf(&b, "The approved checks caught %d of %d bugs planted in the %d Python line(s) this change touched (%.0f%%).\n",
			s.Killed, n, lines, 100*s.Score())
	}
	for _, m := range s.Mutants {
		if m.Outcome == "survived" && m.Reverts {
			fmt.Fprintf(&b, "!! Every approved check passes with this change undone at %s:%d: the checks do not test it.\n", m.Path, m.Line)
		}
	}
	ms := append([]Mutant(nil), s.Mutants...)
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].Outcome == "survived" && ms[j].Outcome != "survived" })
	for _, m := range ms {
		loc := fmt.Sprintf("%s:%d", m.Path, m.Line)
		if m.Outcome == "survived" {
			why := fmt.Sprintf("no approved check notices this bug (%s): a test that would is missing", m.Op)
			if m.Reverts {
				why = "this is the line before the change: the checks pass with or without it"
			}
			fmt.Fprintf(&b, "\n  SURVIVED  %-14s %s\n            %-14s %s\n            %s\n", loc, oneLine(m.Mutated), "now", oneLine(m.Original), why)
		} else {
			fmt.Fprintf(&b, "  caught    %-14s %s   (%s, by %s)\n", loc, oneLine(m.Mutated), m.Op, m.KilledBy)
		}
	}
	if s.Truncated {
		b.WriteString("\n  (more mutants than the limit: only the first ones ran)\n")
	}
	if s.Survived > 0 {
		b.WriteString("\nA surviving mutant can be equivalent to the original: read it before writing the test.\n")
	}
	fmt.Fprintf(&b, "Signed %s + %s · review %s · %s\n", receipt.Alg, receipt.AlgPQ, s.Subject.ReviewID, s.CreatedAt.Format(time.RFC3339))
	return b.String()
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// oneLine trims indentation and drops control characters, so a line from the repository
// cannot rewrite the terminal.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}
