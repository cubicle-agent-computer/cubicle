package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPRPendingGap(t *testing.T) {
	f := &fake{}
	s, do := testServer(t, f)
	id := create(t, do)
	path := "/sandboxes/" + id + "/exec"
	if c, _ := do("POST", path, `{"cmd":"pytest"}`); c != 200 {
		t.Fatal(c)
	}
	f.execCode = 1
	if err := os.Chmod(s.rec.Path(id), 0444); err != nil {
		t.Fatal(err)
	}
	c, _ := do("POST", path, `{"cmd":"pytest"}`)
	os.Chmod(s.rec.Path(id), 0644)
	if c != 500 {
		t.Fatal(c)
	}
	r := receiptOf(t, do, id)
	if r.Verdict == "VERIFIED" {
		t.Errorf("failed check executed, audit append HTTP %d, next receipt %s, incomplete %v", c, r.Verdict, r.Incomplete)
	}
}
func TestPRSnapshotGap(t *testing.T) {
	f := &fake{}
	_, do := testServer(t, f)
	id := create(t, do)
	f.snapErr = errors.New("snapshot unavailable")
	c, _ := do("POST", "/sandboxes/"+id+"/exec", `{"cmd":"pytest"}`)
	r := receiptOf(t, do, id)
	if r.Verdict == "VERIFIED" {
		t.Errorf("snapshot failed, exec HTTP %d, next receipt %s, incomplete %v", c, r.Verdict, r.Incomplete)
	}
}
func TestPRDigestError(t *testing.T) {
	d := t.TempDir()
	tools := t.TempDir()
	os.WriteFile(filepath.Join(d, "x"), []byte("abc"), 0600)
	os.WriteFile(filepath.Join(tools, "find"), []byte("#!/bin/sh\necho 'find failed' >&2\nexit 1\n"), 0700)
	t.Setenv("PATH", tools+":"+os.Getenv("PATH"))
	cmd := exec.Command("sh", "-c", treeDigest, "_", d)
	b, err := cmd.Output()
	if err == nil && hex64RE.MatchString(strings.TrimSpace(string(b))) {
		t.Errorf("file enumeration exited 1, digest command exited 0 with %s", b)
	}
}
