package binding

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
)

// guest runs the embedded walker with the host's python3 (the guest uses GuestPython).
func guest(t *testing.T, dir string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	argv := GuestCommand(dir)
	cmd := exec.Command("python3", argv[1:]...)
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return ParseGuest(code, out.String(), errb.String())
}

// hostDigest reads dir the way the host side sees a snapshot: every regular file.
func hostDigest(t *testing.T, dir string) string {
	t.Helper()
	var files []File
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		files = append(files, File{Path: filepath.ToSlash(rel), Data: b})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	d, err := FilesDigest(files)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Day 10: both implementations agree on the published vectors and on empty, binary and
// Unicode examples.
func TestGuestMatchesHost(t *testing.T) {
	got, err := guest(t, mustAbs(t, "../../testdata/binding/golden"))
	if err != nil || got != golden {
		t.Fatalf("golden: %s %v", got, err)
	}
	for _, name := range []string{"vector"} {
		dir := mustAbs(t, "../../testdata/binding/"+name)
		want, _ := os.ReadFile(dir + ".sha256")
		got, err := guest(t, dir)
		if err != nil || got != strings.Fields(string(want))[0] {
			t.Fatalf("%s: %s %v, want %s", name, got, err, want)
		}
	}
	cases := map[string]map[string]string{
		"empty":   {},
		"binary":  {"b.bin": "\x00\xff\x80\n\r", "z/empty": ""},
		"unicode": {"é/ü.txt": "ü", "日本.md": "x", "A.txt": "upper first", "a.txt": "lower"},
		"hidden":  {".github/workflows/ci.yml": "on: push", ".env": "K=V"},
	}
	for name, files := range cases {
		dir := t.TempDir()
		writeTree(t, dir, files)
		got, err := guest(t, dir)
		if want := hostDigest(t, dir); err != nil || got != want {
			t.Errorf("%s: guest %s %v, host %s", name, got, err, want)
		}
	}
}

func TestGuestSeesEveryChange(t *testing.T) {
	base := map[string]string{"pages.py": "def f(p):\n    return p[-1]\n", "test_pages.py": "x"}
	digest := func(files map[string]string) string {
		dir := t.TempDir()
		writeTree(t, dir, files)
		d, err := guest(t, dir)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	a := digest(base)
	oneByte := map[string]string{"pages.py": "def f(p):\n    return p[-2]\n", "test_pages.py": "x"}
	renamed := map[string]string{"pages2.py": base["pages.py"], "test_pages.py": "x"}
	emptyDir := t.TempDir()
	writeTree(t, emptyDir, base)
	os.Mkdir(filepath.Join(emptyDir, "empty"), 0o755) // empty directories are not part of the digest
	if b := digest(oneByte); b == a {
		t.Error("one-byte change not seen")
	}
	if c := digest(renamed); c == a {
		t.Error("rename not seen")
	}
	if d, _ := guest(t, emptyDir); d != a {
		t.Error("an empty directory changed the digest")
	}
}

// Day 10: a symlink or special file is an unsupported-input outcome, never a digest.
func TestGuestRefusesSpecialFiles(t *testing.T) {
	for name, mk := range map[string]func(dir string) error{
		"symlink":     func(dir string) error { return os.Symlink("/etc/passwd", filepath.Join(dir, "link")) },
		"dir symlink": func(dir string) error { return os.Symlink("/etc", filepath.Join(dir, "sub", "etc")) },
		"fifo":        func(dir string) error { return syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o644) },
		"not utf-8":   func(dir string) error { return os.WriteFile(filepath.Join(dir, "bad\xff"), nil, 0o644) },
	} {
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{"sub/ok.txt": "ok"})
		if err := mk(dir); err != nil {
			t.Fatal(err)
		}
		if d, err := guest(t, dir); !errors.Is(err, ErrGuestUnsupported) {
			t.Errorf("%s: %s %v", name, d, err)
		}
	}
}

// Day 10: empty output, extra lines and failed runs are errors, never equal placeholders.
func TestParseGuest(t *testing.T) {
	ok := "cubicle-files-v1 " + golden + "\n"
	if d, err := ParseGuest(0, ok, ""); err != nil || d != golden {
		t.Fatalf("%s %v", d, err)
	}
	for name, c := range map[string]struct {
		code     int
		out, err string
	}{
		"empty":        {0, "", ""},
		"extra line":   {0, ok + ok, ""},
		"no newline":   {0, strings.TrimSuffix(ok, "\n"), ""},
		"uppercase":    {0, strings.ToUpper(ok), ""},
		"short":        {0, "cubicle-files-v1 abc\n", ""},
		"other format": {0, "cubicle-files-v2 " + golden + "\n", ""},
		"exit 1":       {1, ok, ""},
		"exit 3 other": {3, "", "Traceback ..."},
		"timeout":      {137, "", ""},
	} {
		if d, err := ParseGuest(c.code, c.out, c.err); err == nil || errors.Is(err, ErrGuestUnsupported) {
			t.Errorf("%s: %q %v", name, d, err)
		}
	}
	if _, err := ParseGuest(3, "", "unsupported: link: not a regular file or directory\n"); !errors.Is(err, ErrGuestUnsupported) {
		t.Errorf("unsupported: %v", err)
	}
}

func TestCheckFiles(t *testing.T) {
	ok := []File{{"README.md", []byte("r")}, {"pages.py", []byte("p")}, {"src/a.py", nil}}
	if err := CheckFiles(ok, PilotLimits); err != nil {
		t.Fatal(err)
	}
	lim := Limits{MaxFiles: 3, MaxFileBytes: 4, MaxTotalBytes: 6, MaxPathBytes: 16}
	for name, fs := range map[string][]File{
		"out of order": {{"b", nil}, {"a", nil}},
		"duplicate":    {{"a", nil}, {"a", nil}},
		"case":         {{"A", nil}, {"a", nil}},
		"file and dir": {{"a", nil}, {"a/b", nil}},
		"dot segment":  {{"a/../b", nil}},
		"absolute":     {{"/etc/passwd", nil}},
		".git":         {{".git/config", nil}},
		"empty path":   {{"", nil}},
		"long path":    {{strings.Repeat("x", 17), nil}},
		"big file":     {{"a", []byte("12345")}},
		"total":        {{"a", []byte("1234")}, {"b", []byte("123")}},
		"too many":     {{"a", nil}, {"b", nil}, {"c", nil}, {"d", nil}},
		"lfs pointer":  {{"a", []byte("version https://git-lfs.github.com/spec/v1\n")}},
		"control char": {{"a\tb", nil}},
	} {
		l := lim
		if name == "lfs pointer" {
			l = PilotLimits
		}
		if err := CheckFiles(fs, l); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func mustAbs(t *testing.T, p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
