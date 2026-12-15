// Package binding names the exact code a review ran on: a pull request revision, read
// from Git objects, and a content digest of the files Cubicle received. It imports
// neither audit nor receipt, so both can carry a Subject.
//
// Trust split (decision record 006): an authorized reviewer resolves the Git metadata
// (repository, PR, head, tree). Cubicle independently measures the files it receives
// (FilesSHA256). Whoever consumes the receipt checks both again against values it
// obtained itself, and never copies its expectations from the receipt.
package binding

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// Format is the only subject format this package accepts.
const Format = "cubicle.pr/v1"

// Subject is the revision a review is bound to. The policy is bound separately, by the
// acceptance manifest digest (sha256 of the policy file bytes) already in the record.
//
// A new commit with identical file contents (same git_tree, same files_sha256) is still
// a different subject: strict review needs fresh evidence for every head.
type Subject struct {
	Format      string `json:"format"`
	RepoID      string `json:"repo_id"`      // immutable base repository ID, decimal
	PR          int64  `json:"pr"`           // pull request number, positive
	Head        string `json:"head"`         // full commit ID, lowercase SHA-1 hex
	GitTree     string `json:"git_tree"`     // the head commit's tree ID
	FilesSHA256 string `json:"files_sha256"` // cubicle-files-v1 digest of the files received
	ReviewID    string `json:"review_id"`    // 128-bit random ID, new for every requested run
}

// Validate checks every field's type and length. It doesn't check that the IDs exist.
func (s Subject) Validate() error {
	if s.Format != Format {
		return fmt.Errorf("subject format %q, want %q", s.Format, Format)
	}
	if err := validRepoID(s.RepoID); err != nil {
		return err
	}
	if s.PR <= 0 {
		return fmt.Errorf("subject pr %d: must be positive", s.PR)
	}
	if err := ValidObjectID(s.Head); err != nil {
		return fmt.Errorf("subject head: %w", err)
	}
	if err := ValidObjectID(s.GitTree); err != nil {
		return fmt.Errorf("subject git_tree: %w", err)
	}
	if err := validHex(s.FilesSHA256, 64); err != nil {
		return fmt.Errorf("subject files_sha256: %w", err)
	}
	if err := validHex(s.ReviewID, 32); err != nil {
		return fmt.Errorf("subject review_id: %w", err)
	}
	return nil
}

// ParseSubject decodes and validates one subject. Unknown fields, duplicate fields and
// trailing data are refused.
func ParseSubject(b []byte) (Subject, error) {
	var s Subject
	if err := noDuplicateKeys(b); err != nil {
		return s, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return s, fmt.Errorf("subject: %w", err)
	}
	if _, err := d.Token(); err != io.EOF {
		return s, errors.New("subject: trailing data")
	}
	return s, s.Validate()
}

// NewReviewID returns a fresh 128-bit random review ID. A retry gets a new one.
func NewReviewID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// ValidObjectID accepts a full lowercase SHA-1 Git object ID. Abbreviated, uppercase,
// all-zero and SHA-256 (64-character) IDs are refused in this first pilot.
func ValidObjectID(id string) error {
	if len(id) == 64 {
		return errors.New("SHA-256 Git object IDs are not supported yet")
	}
	return validHex(id, 40)
}

func validHex(s string, n int) error {
	if len(s) != n {
		return fmt.Errorf("%d characters, want %d (abbreviated or wrong kind of ID)", len(s), n)
	}
	zero := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return errors.New("not lowercase hex")
		}
		zero = zero && c == '0'
	}
	if zero {
		return errors.New("all zeros")
	}
	return nil
}

func validRepoID(id string) error {
	if id == "" {
		return errors.New("subject repo_id: empty")
	}
	n, err := strconv.ParseUint(id, 10, 63)
	if err != nil || n == 0 || strconv.FormatUint(n, 10) != id {
		return fmt.Errorf("subject repo_id %q: want a positive decimal ID with no sign or leading zeros", id)
	}
	return nil
}

var subjectKeys = map[string]bool{"format": true, "repo_id": true, "pr": true, "head": true,
	"git_tree": true, "files_sha256": true, "review_id": true}

// noDuplicateKeys rejects a top-level object that names a field twice or spells one in
// another case: encoding/json would otherwise keep the last value, or match "HEAD" to
// "head", without saying so.
func noDuplicateKeys(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	t, err := d.Token()
	if err != nil {
		return fmt.Errorf("subject: %w", err)
	}
	if t != json.Delim('{') {
		return errors.New("subject: not a JSON object")
	}
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return fmt.Errorf("subject: %w", err)
		}
		k, _ := t.(string)
		if !subjectKeys[k] {
			return fmt.Errorf("subject: unknown field %q", k)
		}
		if seen[k] {
			return fmt.Errorf("subject: duplicate field %q", k)
		}
		seen[k] = true
		var skip json.RawMessage
		if err := d.Decode(&skip); err != nil {
			return fmt.Errorf("subject: %w", err)
		}
	}
	return nil
}
