// Command attest asks a review instance to run the approved checks on one commit, verifies
// the signed result locally against the pinned keys, and saves it as an immutable proof.
//
//	CUBICLE_API_KEY=... CUBICLE_REVIEW_TOKEN=... attest -git STORE -head SHA -repo-id ID -pr N \
//	    [-review-id ID] -manifest POLICY -pub PINNED.pem -o PROOF.json [-url URL] [-format text|json]
//
// STORE is the reviewer's own Git object store; the commit's files, tree and content digest are
// read from it, never from a working copy. Credentials come from the environment only.
//
// Exit codes (the strict decision): 0 pass, 1 failed checks or policy, 2 unusable inputs or
// interrupted execution, 3 invalid signatures, 4 missing or mismatched evidence. The proof is
// saved for 0 and 1 (a completed failing run is evidence too), never otherwise.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
	"github.com/cubicle-agent-computer/cubicle/api/reviewcheck"
)

func die(msg ...any) {
	fmt.Fprintln(os.Stderr, append([]any{"attest:"}, msg...)...)
	os.Exit(2)
}

func main() {
	fs := flag.NewFlagSet("attest", flag.ExitOnError)
	store := fs.String("git", "", "the reviewer's Git object store (a bare repository)")
	head := fs.String("head", "", "full commit ID to review")
	repoID := fs.String("repo-id", "", "immutable repository ID (decimal)")
	pr := fs.Int64("pr", 0, "pull request number")
	reviewID := fs.String("review-id", "", "review ID (32 hex); a fresh one when empty")
	manifest := fs.String("manifest", "", "the approved policy file")
	pub := fs.String("pub", "", "pinned public key bundle (P-384 and ML-DSA-65)")
	out := fs.String("o", "", "new file to save the proof to")
	url := fs.String("url", envOr("CUBICLE_REVIEW_URL", "http://127.0.0.1:8795"), "review instance URL")
	format := fs.String("format", "text", "text | json")
	fs.Parse(os.Args[1:])
	if fs.NArg() != 0 || *store == "" || *head == "" || *repoID == "" || *pr <= 0 || *manifest == "" || *pub == "" || *out == "" {
		die("usage: attest -git STORE -head SHA -repo-id ID -pr N -manifest POLICY -pub PINNED -o PROOF [-review-id ID] [-url URL] [-format text|json]")
	}
	if *format != "text" && *format != "json" {
		die("-format must be text or json")
	}
	key, token := os.Getenv("CUBICLE_API_KEY"), os.Getenv("CUBICLE_REVIEW_TOKEN")
	if key == "" || token == "" {
		die("CUBICLE_API_KEY and CUBICLE_REVIEW_TOKEN must be set in the environment")
	}
	if _, err := os.Lstat(*out); !errors.Is(err, os.ErrNotExist) {
		die(*out, "already exists; proofs are never overwritten")
	}
	pemb, err := os.ReadFile(*pub)
	if err != nil {
		die(err)
	}
	keys, err := receipt.ParsePublicPEM(pemb)
	if err != nil || keys.EC == nil || keys.PQ == nil {
		die("the pinned bundle must hold a P-384 and an ML-DSA-65 public key")
	}
	policy, err := os.ReadFile(*manifest) // read once: these bytes are sent and checked
	if err != nil {
		die(err)
	}
	if _, err := reviewcheck.ParsePolicy(policy); err != nil {
		die("approved policy:", err)
	}
	if *reviewID == "" {
		if *reviewID, err = binding.NewReviewID(); err != nil {
			die(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	subject, snap, err := reviewcheck.Expect(ctx, *store, *head, *repoID, *pr, *reviewID)
	if err != nil {
		die(err)
	}
	proof, err := request(ctx, *url, key, token, subject, policy, snap.Files)
	if err != nil {
		die(err)
	}
	res := reviewcheck.EvaluateStrict(proof, keys, subject, policy, time.Now())
	saved := ""
	if res.Decision == reviewcheck.Pass || res.Decision == reviewcheck.Fail {
		if err := publish(*out, proof); err != nil {
			die("saving the proof:", err)
		}
		saved = *out
	}
	if *format == "json" {
		json.NewEncoder(os.Stdout).Encode(struct {
			reviewcheck.Result
			Proof string `json:"proof,omitempty"`
		}{res, saved})
	} else {
		fmt.Print(res.Text())
		if saved != "" {
			fmt.Printf("  proof %s\n", saved)
		} else {
			fmt.Println("  no proof saved")
		}
	}
	os.Exit(res.Exit())
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// request sends one review and returns the response body, the signed envelope.
func request(ctx context.Context, url, key, token string, subject binding.Subject, policy []byte, files []binding.File) ([]byte, error) {
	type file struct {
		Path    string `json:"path"`
		DataB64 string `json:"data_b64"`
	}
	fs := make([]file, len(files))
	for i, f := range files {
		fs[i] = file{f.Path, base64.StdEncoding.EncodeToString(f.Data)}
	}
	body, err := json.Marshal(map[string]any{"subject": subject, "manifest_b64": base64.StdEncoding.EncodeToString(policy), "files": fs})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(url, "/")+"/reviews", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", key)
	req.Header.Set("X-Review-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("review instance: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, reviewcheck.MaxProof+1))
	if err != nil {
		return nil, fmt.Errorf("review instance: reading response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		json.Unmarshal(b, &e)
		return nil, fmt.Errorf("review instance: %s: %s", resp.Status, e.Error)
	}
	return b, nil
}

// publish writes the proof to a temporary file beside out, syncs it, and links it into place:
// the link fails if out exists, so a proof is never overwritten or half-written.
func publish(out string, b []byte) error {
	dir := filepath.Dir(out)
	f, err := os.CreateTemp(dir, ".proof-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Link(tmp, out); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}
