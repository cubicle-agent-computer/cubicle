package binding

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits bound what the exporter will read. They are checked before any blob is read and
// long before a sandbox exists.
type Limits struct {
	MaxFiles      int
	MaxFileBytes  int64
	MaxTotalBytes int64
	MaxPathBytes  int
}

// PilotLimits are the first pilot's request limits (30-day plan, appendix C).
var PilotLimits = Limits{MaxFiles: 128, MaxFileBytes: 512 << 10, MaxTotalBytes: 4 << 20, MaxPathBytes: 1024}

// Snapshot is the exact content of one commit: every tracked file, read from Git objects.
type Snapshot struct {
	Head    string
	GitTree string
	Files   []File // ascending path-byte order
	Digest  string // cubicle-files-v1
}

// UnsupportedError says why a repository can't be reviewed yet. Nothing is dropped
// silently: the first path that doesn't fit stops the export.
type UnsupportedError struct {
	Path   string
	Reason string
	Hint   string
}

func (e *UnsupportedError) Error() string {
	s := "unsupported repository"
	if e.Path != "" {
		s += fmt.Sprintf(": %q", e.Path)
	}
	s += ": " + e.Reason
	if e.Hint != "" {
		s += " (" + e.Hint + ")"
	}
	return s
}

func unsupported(path, reason, hint string) error {
	return &UnsupportedError{Path: path, Reason: reason, Hint: hint}
}

// ExportGit reads the commit head from the Git object store gitDir (a bare repository
// under the reviewer's control, or a .git directory) and returns its files. It never
// reads a working copy, runs no filters, hooks or project scripts, ignores replacement
// objects and refuses to fetch. Only regular 100644 blobs are supported.
func ExportGit(ctx context.Context, gitDir, head string, lim Limits) (Snapshot, error) {
	if err := ValidObjectID(head); err != nil {
		return Snapshot{}, fmt.Errorf("head: %w", err)
	}
	g := gitRunner{dir: gitDir}
	commit, err := g.line(ctx, "rev-parse", "--verify", "--quiet", head+"^{commit}")
	if err != nil || commit != head {
		return Snapshot{}, fmt.Errorf("commit %s is not in the object store %s (fetch it first)", head, gitDir)
	}
	tree, err := g.line(ctx, "rev-parse", "--verify", "--quiet", head+"^{tree}")
	if err != nil {
		return Snapshot{}, fmt.Errorf("tree of %s: %w", head, err)
	}
	if err := ValidObjectID(tree); err != nil {
		return Snapshot{}, fmt.Errorf("tree of %s: %w", head, err)
	}
	maxList := int64(lim.MaxFiles+1) * int64(lim.MaxPathBytes+64)
	list, err := g.run(ctx, maxList, "ls-tree", "--full-tree", "-r", "-z", head)
	if err != nil {
		var big *tooLarge
		if errors.As(err, &big) {
			return Snapshot{}, unsupported("", fmt.Sprintf("file list over %d bytes: more than %d files or paths over %d bytes", maxList, lim.MaxFiles, lim.MaxPathBytes), "review a smaller repository")
		}
		return Snapshot{}, fmt.Errorf("ls-tree %s: %w", head, err)
	}
	type blob struct{ path, oid string }
	var blobs []blob
	seen, folded := map[string]bool{}, map[string]string{}
	for _, rec := range bytes.Split(list, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, path, ok := strings.Cut(string(rec), "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return Snapshot{}, fmt.Errorf("ls-tree: malformed record %q", rec)
		}
		mode, typ, oid := f[0], f[1], f[2]
		if err := checkPath(path, lim); err != nil {
			return Snapshot{}, err
		}
		if mode != "100644" || typ != "blob" {
			return Snapshot{}, unsupported(path, modeReason(mode, typ), "only regular non-executable files are supported in this pilot")
		}
		if err := ValidObjectID(oid); err != nil {
			return Snapshot{}, fmt.Errorf("ls-tree: %q: %w", path, err)
		}
		if seen[path] {
			return Snapshot{}, unsupported(path, "listed twice", "")
		}
		if other, ok := folded[foldPath(path)]; ok {
			return Snapshot{}, unsupported(path, fmt.Sprintf("differs from %q only in case", other), "rename one of them")
		}
		seen[path], folded[foldPath(path)] = true, path
		if len(blobs) == lim.MaxFiles {
			return Snapshot{}, unsupported("", fmt.Sprintf("more than %d files", lim.MaxFiles), "review a smaller repository")
		}
		blobs = append(blobs, blob{path, oid})
	}
	if p, why := dirCollision(seen, folded); why != "" {
		return Snapshot{}, unsupported(p, why, "")
	}
	// Sizes first, so an oversize repository stops before any content is read.
	sizes := make([]int64, len(blobs))
	var total int64
	for i, b := range blobs {
		s, err := g.line(ctx, "cat-file", "-s", b.oid)
		if err != nil {
			return Snapshot{}, fmt.Errorf("size of %q: %w", b.path, err)
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			return Snapshot{}, fmt.Errorf("size of %q: %q", b.path, s)
		}
		if n > lim.MaxFileBytes {
			return Snapshot{}, unsupported(b.path, fmt.Sprintf("%d bytes, over the %d-byte file limit", n, lim.MaxFileBytes), "")
		}
		if total += n; total > lim.MaxTotalBytes {
			return Snapshot{}, unsupported(b.path, fmt.Sprintf("total content over the %d-byte limit", lim.MaxTotalBytes), "")
		}
		sizes[i] = n
	}
	snap := Snapshot{Head: head, GitTree: tree}
	for i, b := range blobs {
		data, err := g.run(ctx, sizes[i], "cat-file", "blob", b.oid)
		if err != nil {
			return Snapshot{}, fmt.Errorf("read %q: %w", b.path, err)
		}
		if int64(len(data)) != sizes[i] || gitBlobID(data) != b.oid {
			return Snapshot{}, fmt.Errorf("read %q: content doesn't match object %s", b.path, b.oid)
		}
		if isLFSPointer(data) {
			return Snapshot{}, unsupported(b.path, "Git LFS pointer: the content is not in Git", "commit the file itself")
		}
		snap.Files = append(snap.Files, File{Path: b.path, Data: data})
	}
	sort.Slice(snap.Files, func(i, j int) bool { return snap.Files[i].Path < snap.Files[j].Path })
	if snap.Digest, err = FilesDigest(snap.Files); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// foldPath is the key two paths share when a case-insensitive file system would treat
// them as one: each rune becomes the smallest rune of its Unicode simple case-folding orbit,
// the equivalence strings.EqualFold uses (so "Σ", "σ" and "ς" share a key). Only keys are
// folded; paths keep their bytes for hashing.
func foldPath(p string) string {
	var b strings.Builder
	b.Grow(len(p))
	for _, r := range p {
		m := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			m = min(m, f)
		}
		b.WriteRune(m)
	}
	return b.String()
}

// dirCollision finds a file whose path, case-folded, is also a directory of another file
// ("Docs" beside "docs/index.txt"), which no file system can hold. folded maps foldPath of
// each file to its path. It returns the offending path and the reason, or "".
func dirCollision(seen map[string]bool, folded map[string]string) (string, string) {
	for p := range seen {
		for i := strings.IndexByte(p, '/'); i >= 0; i = next(p, i) {
			other, ok := folded[foldPath(p[:i])]
			switch {
			case !ok:
			case other == p[:i]:
				return p, fmt.Sprintf("%q is both a file and a directory", other)
			default:
				return p, fmt.Sprintf("file %q and directory %q differ only in case", other, p[:i])
			}
		}
	}
	return "", ""
}

func next(p string, i int) int {
	j := strings.IndexByte(p[i+1:], '/')
	if j < 0 {
		return -1
	}
	return i + 1 + j
}

// checkPath accepts a relative POSIX path in valid UTF-8 with no empty, "." or ".."
// component and no ".git" component in any case. Backslashes and control characters
// are refused as ambiguous.
func checkPath(p string, lim Limits) error {
	switch {
	case p == "":
		return unsupported(p, "empty path", "")
	case len(p) > lim.MaxPathBytes:
		return unsupported(preview(p), fmt.Sprintf("path over %d bytes", lim.MaxPathBytes), "")
	case !utf8.ValidString(p):
		return unsupported(p, "path is not valid UTF-8", "rename it")
	case strings.HasPrefix(p, "/"):
		return unsupported(p, "absolute path", "")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return unsupported(p, "control character or backslash in path", "rename it")
		}
	}
	for _, c := range strings.Split(p, "/") {
		switch {
		case c == "":
			return unsupported(p, "empty path component", "")
		case c == "." || c == "..":
			return unsupported(p, "dot segment in path", "")
		case strings.EqualFold(c, ".git"):
			return unsupported(p, "reserved .git component", "")
		}
	}
	return nil
}

// preview shortens a long path for an error message, at a UTF-8 boundary.
func preview(p string) string {
	if len(p) <= 64 {
		return p
	}
	i := 64
	for i > 0 && !utf8.RuneStart(p[i]) {
		i--
	}
	return p[:i] + "…"
}

func modeReason(mode, typ string) string {
	switch {
	case mode == "120000":
		return "symbolic link"
	case mode == "100755":
		return "executable file"
	case mode == "160000" || typ == "commit":
		return "submodule"
	}
	return fmt.Sprintf("unsupported entry (mode %s, type %s)", mode, typ)
}

func isLFSPointer(b []byte) bool {
	return len(b) < 1024 && bytes.HasPrefix(b, []byte("version https://git-lfs.github.com/spec/"))
}

// gitBlobID is the SHA-1 object ID Git gives these bytes as a blob.
func gitBlobID(b []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(b))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

type gitRunner struct{ dir string }

type tooLarge struct{ max int64 }

func (e *tooLarge) Error() string { return fmt.Sprintf("output over %d bytes", e.max) }

// capped is a writer that refuses to grow past max bytes.
type capped struct {
	buf bytes.Buffer
	max int64
	err error
}

func (c *capped) Write(p []byte) (int, error) {
	if int64(c.buf.Len()+len(p)) > c.max {
		c.err = &tooLarge{c.max}
		return 0, c.err
	}
	return c.buf.Write(p)
}

// run executes one git command as an argv array with a clean environment: no global or
// system config, no replacement objects, no prompts and no network.
func (g gitRunner) run(ctx context.Context, max int64, args ...string) ([]byte, error) {
	argv := append([]string{"--no-replace-objects", "-c", "protocol.allow=never", "--git-dir", g.dir}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "HOME=/nonexistent"}
	out := &capped{max: max}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &stderr
	err := cmd.Run()
	if out.err != nil {
		return nil, out.err
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("git %s: %v %s", args[0], err, msg)
	}
	return out.buf.Bytes(), nil
}

func (g gitRunner) line(ctx context.Context, args ...string) (string, error) {
	b, err := g.run(ctx, 4096, args...)
	return strings.TrimSpace(string(b)), err
}
