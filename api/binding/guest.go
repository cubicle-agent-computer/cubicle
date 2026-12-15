package binding

import (
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

//go:embed guest.py
var guestPy string

// GuestPython is the interpreter the guest walker runs with: an absolute path on the
// image's read-only root, so nothing a check writes (e.g. ~/.local/bin/python3) can stand
// in for it.
const GuestPython = "/usr/local/bin/python3"

// GuestCommand is the argv that measures workdir inside the guest: the walker from
// guest.py, run isolated (-I: no environment, user site or working directory on the import
// path), without bytecode (-B) and without site (-S).
func GuestCommand(workdir string) []string {
	return []string{GuestPython, "-I", "-B", "-S", "-c", guestPy, workdir}
}

var guestOutRE = regexp.MustCompile(`^` + DigestFormat + ` ([0-9a-f]{64})\n$`)

// ErrGuestUnsupported means the guest work directory holds something the digest can't
// describe (a symlink, a special file, a path that isn't UTF-8).
var ErrGuestUnsupported = errors.New("unsupported file in the guest work directory")

// ParseGuest reads the walker's result. Anything but exit 0 and exactly one digest line is
// an error: an unreadable measurement is never a measurement.
func ParseGuest(exitCode int, stdout, stderr string) (string, error) {
	if exitCode == 3 && strings.HasPrefix(stderr, "unsupported: ") {
		return "", fmt.Errorf("%w: %s", ErrGuestUnsupported, strings.TrimSpace(strings.TrimPrefix(stderr, "unsupported: ")))
	}
	if exitCode != 0 {
		return "", fmt.Errorf("guest digest: exit %d", exitCode)
	}
	m := guestOutRE.FindStringSubmatch(stdout)
	if m == nil {
		return "", errors.New("guest digest: unexpected output")
	}
	return m[1], nil
}

// CheckFiles validates a file set sent for review against the same rules ExportGit applies
// to a Git tree: strictly ascending path-byte order (so no duplicates), safe UTF-8 paths, no
// case or file/directory collisions, no LFS pointers, and the limits.
func CheckFiles(files []File, lim Limits) error {
	if len(files) > lim.MaxFiles {
		return unsupported("", fmt.Sprintf("more than %d files", lim.MaxFiles), "")
	}
	seen, folded := map[string]bool{}, map[string]string{}
	var total int64
	for i, f := range files {
		if err := checkPath(f.Path, lim); err != nil {
			return err
		}
		if i > 0 && files[i-1].Path >= f.Path {
			return fmt.Errorf("files must be in ascending path-byte order without duplicates (%q after %q)", f.Path, files[i-1].Path)
		}
		if other, ok := folded[strings.ToLower(f.Path)]; ok {
			return unsupported(f.Path, fmt.Sprintf("differs from %q only in case", other), "rename one of them")
		}
		seen[f.Path], folded[strings.ToLower(f.Path)] = true, f.Path
		n := int64(len(f.Data))
		if n > lim.MaxFileBytes {
			return unsupported(f.Path, fmt.Sprintf("%d bytes, over the %d-byte file limit", n, lim.MaxFileBytes), "")
		}
		if total += n; total > lim.MaxTotalBytes {
			return unsupported(f.Path, fmt.Sprintf("total content over the %d-byte limit", lim.MaxTotalBytes), "")
		}
		if isLFSPointer(f.Data) {
			return unsupported(f.Path, "Git LFS pointer: the content is not in Git", "")
		}
	}
	for p := range seen {
		for i := strings.IndexByte(p, '/'); i >= 0; i = next(p, i) {
			if seen[p[:i]] {
				return unsupported(p, fmt.Sprintf("%q is both a file and a directory", p[:i]), "")
			}
		}
	}
	return nil
}
