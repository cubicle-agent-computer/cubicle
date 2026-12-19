package binding

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"
)

// DigestFormat names the content digest below.
const DigestFormat = "cubicle-files-v1"

// Entry is one regular file as the digest sees it: no mode, owner, time or directory.
type Entry struct {
	Path   string // relative POSIX path, no leading "./"
	Size   int64
	SHA256 [32]byte // of the content
}

// File is one regular file with its bytes.
type File struct {
	Path string
	Data []byte
}

func (f File) Entry() Entry {
	return Entry{Path: f.Path, Size: int64(len(f.Data)), SHA256: sha256.Sum256(f.Data)}
}

// DigestEntries computes cubicle-files-v1:
//
//	SHA-256 of "cubicle-files-v1" 0x00, then for each file in ascending unsigned
//	path-byte order: path length (4 bytes, big-endian), path bytes, content length
//	(8 bytes, big-endian), SHA-256 of the content (32 raw bytes).
//
// The result is 64 lowercase hex characters. Duplicate or empty paths are refused.
// Entries carry content hashes, so large files can be hashed as they stream.
func DigestEntries(entries []Entry) (string, error) {
	es := append([]Entry(nil), entries...)
	sort.Slice(es, func(i, j int) bool { return es[i].Path < es[j].Path }) // Go compares strings bytewise
	h := sha256.New()
	h.Write([]byte(DigestFormat + "\x00"))
	var n4 [4]byte
	var n8 [8]byte
	for i, e := range es {
		if e.Path == "" || uint64(len(e.Path)) > 1<<32-1 || e.Size < 0 {
			return "", fmt.Errorf("digest: bad entry %q", e.Path)
		}
		if i > 0 && es[i-1].Path == e.Path {
			return "", fmt.Errorf("digest: duplicate path %q", e.Path)
		}
		binary.BigEndian.PutUint32(n4[:], uint32(len(e.Path)))
		h.Write(n4[:])
		h.Write([]byte(e.Path))
		binary.BigEndian.PutUint64(n8[:], uint64(e.Size))
		h.Write(n8[:])
		h.Write(e.SHA256[:])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FilesDigest is DigestEntries over files held in memory.
func FilesDigest(files []File) (string, error) {
	es := make([]Entry, len(files))
	for i, f := range files {
		es[i] = f.Entry()
	}
	return DigestEntries(es)
}
