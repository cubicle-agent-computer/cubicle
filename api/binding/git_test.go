package binding

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid",
		"-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, rel string, data []byte, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, mode); err != nil {
		t.Fatal(err)
	}
}

var committed = []File{
	{"empty.txt", []byte{}},
	{"data.bin", []byte{0, 1, 2, 0xfe, 0xff, '\r', '\n'}},
	{"name with spaces.txt", []byte("spaces\n")},
	{"src/pkg/mod.py", []byte("def f():\n    return 1\n")},
	{"docs/guide/intro.md", []byte("# Intro\r\n")},
}

// newRepo commits the files above in a fresh repository.
func newRepo(t *testing.T) (dir, head string) {
	t.Helper()
	dir = t.TempDir()
	git(t, dir, "init", "-q")
	for _, f := range committed {
		write(t, dir, f.Path, f.Data, 0o644)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "one")
	return dir, git(t, dir, "rev-parse", "HEAD")
}

func export(t *testing.T, dir, head string) (Snapshot, error) {
	t.Helper()
	return ExportGit(context.Background(), filepath.Join(dir, ".git"), head, PilotLimits)
}

func TestGitExport(t *testing.T) {
	dir, head := newRepo(t)
	snap, err := export(t, dir, head)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := FilesDigest(committed)
	if snap.Head != head || snap.GitTree != git(t, dir, "rev-parse", "HEAD^{tree}") || snap.Digest != want {
		t.Fatalf("snapshot %s %s %s, want digest %s", snap.Head, snap.GitTree, snap.Digest, want)
	}
	if len(snap.Files) != len(committed) {
		t.Fatalf("%d files", len(snap.Files))
	}
	for i := 1; i < len(snap.Files); i++ {
		if snap.Files[i-1].Path >= snap.Files[i].Path {
			t.Fatal("files not in path-byte order")
		}
	}
	for _, f := range snap.Files {
		for _, c := range committed {
			if c.Path == f.Path && string(c.Data) != string(f.Data) {
				t.Fatalf("%s: bytes differ", f.Path)
			}
		}
	}

	// The working copy has no effect: dirty a tracked file, add an untracked one.
	write(t, dir, "src/pkg/mod.py", []byte("changed\n"), 0o644)
	write(t, dir, "untracked.txt", []byte("x"), 0o644)
	again, err := export(t, dir, head)
	if err != nil || again.Digest != snap.Digest {
		t.Fatalf("working copy changed the snapshot: %v", err)
	}

	// A bare store gives the same snapshot.
	bare := filepath.Join(t.TempDir(), "store.git")
	git(t, dir, "clone", "-q", "--bare", dir, bare)
	b, err := ExportGit(context.Background(), bare, head, PilotLimits)
	if err != nil || b.Digest != snap.Digest || b.GitTree != snap.GitTree {
		t.Fatalf("bare store: %v", err)
	}

	// A replacement object is ignored.
	orig := git(t, dir, "rev-parse", "HEAD:name with spaces.txt")
	write(t, dir, "repl.txt", []byte("replaced\n"), 0o644)
	repl := git(t, dir, "hash-object", "-w", "repl.txt")
	git(t, dir, "replace", orig, repl)
	r, err := export(t, dir, head)
	if err != nil || r.Digest != snap.Digest {
		t.Fatalf("replacement object changed the snapshot: %v", err)
	}
}

func TestGitCommittedChanges(t *testing.T) {
	dir, head := newRepo(t)
	base, _ := export(t, dir, head)

	write(t, dir, "data.bin", []byte{0, 1, 2, 0xfe, 0xfe, '\r', '\n'}, 0o644)
	git(t, dir, "commit", "-q", "-am", "byte")
	h2 := git(t, dir, "rev-parse", "HEAD")
	s2, err := export(t, dir, h2)
	if err != nil || s2.Digest == base.Digest {
		t.Fatalf("changed byte kept the digest: %v", err)
	}

	git(t, dir, "mv", "empty.txt", "empty2.txt")
	git(t, dir, "commit", "-q", "-m", "rename")
	h3 := git(t, dir, "rev-parse", "HEAD")
	s3, err := export(t, dir, h3)
	if err != nil || s3.Digest == s2.Digest {
		t.Fatalf("renamed path kept the digest: %v", err)
	}

	// A new commit with the same tree has the same content digest and tree but a new
	// head. Strict review still needs fresh evidence for it (decision record 006, row D).
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "empty")
	h4 := git(t, dir, "rev-parse", "HEAD")
	s4, err := export(t, dir, h4)
	if err != nil || s4.Digest != s3.Digest || s4.GitTree != s3.GitTree || s4.Head == s3.Head {
		t.Fatalf("same-tree commit: %v %+v", err, s4)
	}

	// The earlier head still exports exactly as before.
	if s, _ := export(t, dir, head); s.Digest != base.Digest {
		t.Fatal("old head changed")
	}
}

func TestGitHeadMustBeFullCommit(t *testing.T) {
	dir, head := newRepo(t)
	for name, h := range map[string]string{
		"abbreviated": head[:12],
		"uppercase":   strings.ToUpper(head),
		"all zeros":   strings.Repeat("0", 40),
		"absent":      strings.Repeat("ab", 20),
		"tree":        git(t, dir, "rev-parse", "HEAD^{tree}"),
		"blob":        git(t, dir, "rev-parse", "HEAD:empty.txt"),
	} {
		if _, err := export(t, dir, h); err == nil {
			t.Errorf("%s head accepted", name)
		}
	}
	git(t, dir, "tag", "-a", "-m", "t", "v1")
	if _, err := export(t, dir, git(t, dir, "rev-parse", "v1")); err == nil {
		t.Error("annotated tag object accepted as head")
	}
}

func wantUnsupported(t *testing.T, err error, path, reason string) {
	t.Helper()
	var u *UnsupportedError
	if !errors.As(err, &u) {
		t.Fatalf("want unsupported %q, got %v", reason, err)
	}
	if u.Path != path || !strings.Contains(u.Reason, reason) {
		t.Fatalf("got %q: %q, want %q: %q", u.Path, u.Reason, path, reason)
	}
}

func TestGitUnsupported(t *testing.T) {
	commit := func(t *testing.T, setup func(dir string)) (string, string) {
		dir, _ := newRepo(t)
		setup(dir)
		git(t, dir, "add", "--ignore-removal", ".") // keep the gitlink, which has no directory
		git(t, dir, "commit", "-q", "-m", "x")
		return dir, git(t, dir, "rev-parse", "HEAD")
	}
	t.Run("symlink", func(t *testing.T) {
		dir, h := commit(t, func(dir string) { os.Symlink("empty.txt", filepath.Join(dir, "link")) })
		_, err := export(t, dir, h)
		wantUnsupported(t, err, "link", "symbolic link")
	})
	t.Run("executable", func(t *testing.T) {
		dir, h := commit(t, func(dir string) { write(t, dir, "run.sh", []byte("#!/bin/sh\n"), 0o755) })
		_, err := export(t, dir, h)
		wantUnsupported(t, err, "run.sh", "executable")
	})
	t.Run("submodule", func(t *testing.T) {
		dir, h := commit(t, func(dir string) {
			git(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",vendor/lib")
		})
		_, err := export(t, dir, h)
		wantUnsupported(t, err, "vendor/lib", "submodule")
	})
	t.Run("lfs pointer", func(t *testing.T) {
		dir, h := commit(t, func(dir string) {
			write(t, dir, "model.bin", []byte("version https://git-lfs.github.com/spec/v1\noid sha256:"+strings.Repeat("a", 64)+"\nsize 9\n"), 0o644)
		})
		_, err := export(t, dir, h)
		wantUnsupported(t, err, "model.bin", "LFS")
	})
	t.Run("case collision", func(t *testing.T) {
		// Staged through the index, so the test also runs on case-insensitive filesystems.
		dir, h := commit(t, func(dir string) {
			blob := git(t, dir, "rev-parse", "HEAD:empty.txt")
			git(t, dir, "update-index", "--add", "--cacheinfo", "100644,"+blob+",Empty.txt")
		})
		_, err := export(t, dir, h)
		wantUnsupported(t, err, "empty.txt", "only in case") // ls-tree lists "Empty.txt" first
	})
	t.Run("file too large", func(t *testing.T) {
		dir, h := commit(t, func(dir string) { write(t, dir, "big", make([]byte, PilotLimits.MaxFileBytes+1), 0o644) })
		_, err := export(t, dir, h)
		wantUnsupported(t, err, "big", "file limit")
	})
	t.Run("total too large", func(t *testing.T) {
		dir, h := commit(t, func(dir string) {
			for i := 0; i < 9; i++ {
				write(t, dir, "big"+string(rune('0'+i)), make([]byte, PilotLimits.MaxFileBytes-int64(i)), 0o644)
			}
		})
		_, err := export(t, dir, h)
		wantUnsupported(t, err, "big8", "total content")
	})
	t.Run("too many files", func(t *testing.T) {
		dir, h := commit(t, func(dir string) {
			for i := 0; i < PilotLimits.MaxFiles; i++ {
				write(t, dir, filepath.Join("many", strings.Repeat("x", i%7)+string(rune('a'+i%26))+strings.Repeat("y", i/26)), nil, 0o644)
			}
		})
		_, err := export(t, dir, h)
		wantUnsupported(t, err, "", "more than 128 files")
	})
}

func TestCheckPath(t *testing.T) {
	for _, p := range []string{"a", "a/b.txt", "dir with space/x", "ünï/côdé.py", ".github/workflows/ci.yml", ".gitignore", "a.git/x"} {
		if err := checkPath(p, PilotLimits); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, p := range []string{"", "/abs", "a//b", "a/", "./a", "a/../b", "a/./b", ".git/config", "x/.GIT/y", ".Git",
		"bad\xffutf8", "tab\there", "back\\slash", "nl\n", strings.Repeat("x", 1025)} {
		if err := checkPath(p, PilotLimits); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
	// A small custom limit and paths shorter than the 64-byte preview must not panic, and a
	// long multi-byte path is cut at a character boundary.
	small := Limits{MaxPathBytes: 4}
	for _, p := range []string{"ab.py", strings.Repeat("é", 40)} {
		err := checkPath(p, small)
		var u *UnsupportedError
		if !errors.As(err, &u) || !utf8.ValidString(u.Path) || !strings.Contains(u.Reason, "over 4 bytes") {
			t.Errorf("%q: %v", p, err)
		}
	}
}

// A partial clone is missing blobs. The exporter must fail rather than fetch them.
func TestGitNeverFetches(t *testing.T) {
	src, head := newRepo(t)
	git(t, src, "config", "uploadpack.allowFilter", "true")
	part := filepath.Join(t.TempDir(), "part.git")
	git(t, src, "clone", "-q", "--bare", "--filter=blob:none", "file://"+src, part)
	_, err := ExportGit(context.Background(), part, head, PilotLimits)
	if err == nil || !strings.Contains(err.Error(), "size of") {
		t.Fatalf("partial clone: want a failed size lookup with no fetch, got %v", err)
	}
	// Control: plain Git does fetch the missing blob from this store, so the refusal above
	// comes from the exporter's settings.
	if got := git(t, part, "cat-file", "-s", git(t, src, "rev-parse", "HEAD:src/pkg/mod.py")); got != "22" {
		t.Fatalf("control fetch: size %s", got)
	}
}
