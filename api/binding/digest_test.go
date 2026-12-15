package binding

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Appendix B golden vector: a.txt = 41 0a, src/b.bin = 00 ff.
const golden = "79b193e9085d8b4f0e9f42eb40844fbda76ae72c9e532e412694153cc5cd5fce"

func TestDigestGolden(t *testing.T) {
	got, err := FilesDigest([]File{{"src/b.bin", []byte{0, 0xff}}, {"a.txt", []byte("A\n")}})
	if err != nil || got != golden {
		t.Fatalf("got %s %v, want %s", got, err, golden)
	}
}

// The committed vectors' expected digests come from testdata/binding/files_digest.py, a
// separate stdlib Python implementation.
func TestDigestCommittedVectors(t *testing.T) {
	for _, name := range []string{"golden", "vector"} {
		dir := filepath.Join("../../testdata/binding", name)
		var files []File
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			files = append(files, File{filepath.ToSlash(rel), b})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		want, _ := os.ReadFile(filepath.Join("../../testdata/binding", name+".sha256"))
		got, err := FilesDigest(files)
		if err != nil || got != strings.TrimSpace(string(want)) {
			t.Fatalf("%s: got %s %v, want %s", name, got, err, want)
		}
	}
}

func TestDigestRules(t *testing.T) {
	base := []File{{"a.txt", []byte("A\n")}, {"src/b.bin", []byte{0, 0xff}}}
	d0, _ := FilesDigest(base)
	// Order of input doesn't matter; byte order is used, not case-folded order.
	rev, _ := FilesDigest([]File{base[1], base[0]})
	if rev != d0 {
		t.Fatal("input order changed the digest")
	}
	for name, fs := range map[string][]File{
		"changed byte":  {{"a.txt", []byte("B\n")}, base[1]},
		"renamed path":  {{"a2.txt", []byte("A\n")}, base[1]},
		"added file":    append(append([]File(nil), base...), File{"c", nil}),
		"empty added":   append(append([]File(nil), base...), File{"empty", []byte{}}),
		"moved content": {{"a.txt", []byte{0, 0xff}}, {"src/b.bin", []byte("A\n")}},
	} {
		if d, _ := FilesDigest(fs); d == d0 {
			t.Errorf("%s: digest unchanged", name)
		}
	}
	// Length framing: moving a byte between path and content changes the digest.
	x, _ := FilesDigest([]File{{"ab", []byte("c")}})
	y, _ := FilesDigest([]File{{"a", []byte("bc")}})
	if x == y {
		t.Fatal("framing is ambiguous")
	}
	if _, err := FilesDigest([]File{{"a", nil}, {"a", nil}}); err == nil {
		t.Fatal("duplicate path accepted")
	}
	if _, err := FilesDigest([]File{{"", nil}}); err == nil {
		t.Fatal("empty path accepted")
	}
	// Byte order: "Z" (0x5a) sorts before "a" (0x61).
	a := []Entry{File{"a", nil}.Entry(), File{"Z", nil}.Entry()}
	b := []Entry{a[1], a[0]}
	da, _ := DigestEntries(a)
	db, _ := DigestEntries(b)
	if da != db {
		t.Fatal("entry order changed the digest")
	}
}
