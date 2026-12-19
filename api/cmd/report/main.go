// Command report writes the offline review report (plan Days 22–25, Spec H).
//
//	report -git STORE -head SHA -repo-id ID -pr N -review-id ID -manifest POLICY -pub PINNED \
//	    -out FILE [-current-head SHA] [-baseline EARLIER_PROOF] [-replay AUDIT_LOG] \
//	    [-format html|json] [-replace] proof.json
//	report -public-demo -out FILE [-replace]
//
// The first form takes the same independent evidence as verify -strict and makes the same
// decision; its exit code is that decision's (0 pass, 1 fail, 2 unusable inputs, 3 invalid
// signatures, 4 mismatch or superseded). The page is private: it is created 0600 and an
// existing file is kept unless -replace is given. -replay links a replay of the review
// instance's audit log, written next to the report, only if the log's hash chain is intact
// and it is for the proof's own sandbox.
//
// The second form reads nothing but the synthetic examples built into this binary. There is
// no way to publish a real proof with it.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
	"github.com/cubicle-agent-computer/cubicle/api/replay"
	"github.com/cubicle-agent-computer/cubicle/api/report"
	"github.com/cubicle-agent-computer/cubicle/api/reviewcheck"
)

const usage = `usage: cubicle report -git STORE -head SHA -repo-id ID -pr N -review-id ID -manifest POLICY -pub PINNED
                      -out FILE [-current-head SHA] [-baseline EARLIER_PROOF] [-replay AUDIT_LOG]
                      [-format html|json] [-replace] proof.json
       cubicle report -public-demo -out FILE [-replace]`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprintln(stderr, usage) }
	store := fs.String("git", "", "the reviewer's Git object store")
	head := fs.String("head", "", "the commit under review (full ID)")
	repoID := fs.String("repo-id", "", "repository ID")
	pr := fs.Int64("pr", 0, "pull request number")
	reviewID := fs.String("review-id", "", "the review ID that was requested")
	manifest := fs.String("manifest", "", "the approved policy file")
	pubPath := fs.String("pub", "", "the pinned public key bundle")
	current := fs.String("current-head", "", "the pull request's head, read again just before (full ID)")
	baseline := fs.String("baseline", "", "an earlier proof for the same pull request and policy, to compare with")
	replayLog := fs.String("replay", "", "the review instance's audit log, to link as a local replay")
	format := fs.String("format", "html", "html | json")
	out := fs.String("out", "", "where to write the report (a new file unless -replace)")
	replace := fs.Bool("replace", false, "replace an existing file at -out")
	demo := fs.Bool("public-demo", false, "write the public demonstration from the built-in synthetic examples")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	fail := func(msg ...any) int {
		fmt.Fprintln(stderr, append([]any{"cubicle report:"}, msg...)...)
		return 2
	}
	if *out == "" {
		return fail("-out is required: the report is only written to a file you name\n" + usage)
	}
	if *demo {
		for name := range set {
			if name != "public-demo" && name != "out" && name != "replace" {
				return fail("-public-demo takes only -out and -replace: it never reads a real proof")
			}
		}
		if fs.NArg() != 0 {
			return fail("-public-demo takes no proof: it never reads a real proof")
		}
		views, err := report.Demo()
		var b bytes.Buffer
		if err == nil {
			err = report.PublicHTML(&b, views)
		}
		if err == nil {
			err = write(*out, b.Bytes(), 0o644, *replace)
		}
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "wrote", *out, "(synthetic example)")
		return 0
	}
	if fs.NArg() != 1 || *store == "" || *head == "" || *repoID == "" || *pr <= 0 || *reviewID == "" || *manifest == "" || *pubPath == "" {
		return fail("missing inputs\n" + usage)
	}
	if *format != "html" && *format != "json" || *format == "json" && *replayLog != "" {
		return fail("-format is html or json, and -replay needs html")
	}
	if err := (reviewcheck.Report{RepoID: *repoID, PR: strconv.FormatInt(*pr, 10), ExpectedHead: *head, CurrentHead: *current}).Validate(); err != nil {
		return fail(err)
	}
	in := report.Inputs{CurrentHead: *current, Now: time.Now()}
	var err error
	read := func(path string) []byte {
		if err != nil {
			return nil
		}
		var b []byte
		b, err = os.ReadFile(path)
		return b
	}
	pem := read(*pubPath)
	in.Policy, in.Proof = read(*manifest), read(fs.Arg(0))
	if *baseline != "" {
		in.Baseline = read(*baseline)
	}
	if err == nil {
		in.Pub, err = receipt.ParsePublicPEM(pem)
	}
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	in.Expected, _, err = reviewcheck.Expect(ctx, *store, *head, *repoID, *pr, *reviewID)
	if err != nil { // EvaluateStrict then reports the unusable expectation as ERROR INPUT_INVALID
		fmt.Fprintln(stderr, "cubicle report: expected revision:", err)
		in.Expected = binding.Subject{Format: binding.Format, RepoID: *repoID, PR: *pr, Head: *head, ReviewID: *reviewID}
	}
	r := report.Build(in)
	if *replayLog != "" {
		r.Replay = linkReplay(*replayLog, *out, r, *replace)
	}
	var b bytes.Buffer
	if *format == "json" {
		enc := json.NewEncoder(&b)
		enc.SetIndent("", "  ")
		err = enc.Encode(r)
	} else {
		err = report.HTML(&b, r)
	}
	if err == nil {
		err = write(*out, b.Bytes(), 0o600, *replace)
	}
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "%s %s: wrote %s\n", r.Decision, r.Reason, *out)
	return r.Exit
}

// linkReplay renders the audit log next to the report if it belongs to the proof's sandbox.
// Whatever goes wrong, the report is still written: it does not depend on the replay.
func linkReplay(logPath, out string, r report.Report, replace bool) *report.Replay {
	src := "verification: the Cubicle review instance's audit log"
	no := func(why string) *report.Replay {
		return &report.Replay{Source: src, Note: "The local replay is not linked: " + why + "."}
	}
	if r.Evidence == nil {
		return no("the proof could not be verified, so its sandbox is unknown")
	}
	evs, err := audit.Read(logPath)
	if err != nil || len(evs) == 0 {
		return no("the log could not be read, or its hash chain is broken")
	}
	for _, e := range evs {
		if e.Sandbox != r.Evidence.Sandbox {
			return no("the log is for another sandbox")
		}
	}
	var b bytes.Buffer
	if err := replay.Render(&b, evs, ""); err != nil {
		return no("it could not be rendered")
	}
	file := strings.TrimSuffix(filepath.Base(out), filepath.Ext(out)) + ".replay.html"
	if err := write(filepath.Join(filepath.Dir(out), file), b.Bytes(), 0o600, replace); err != nil {
		return no(err.Error())
	}
	return &report.Replay{File: file, Source: src,
		Note: "It is a separate local log: its hash chain is intact and it is for the proof's sandbox, but the proof's signature does not cover its contents."}
}

// write creates path with mode. Without replace an existing file (or link) is never touched;
// with it, the new content is written beside it and renamed over it.
func write(path string, data []byte, mode os.FileMode, replace bool) error {
	if !replace {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s exists: choose a new file, or pass -replace", path)
		}
		if err != nil {
			return err
		}
		if _, err = f.Write(data); err != nil {
			f.Close()
			os.Remove(path)
			return err
		}
		return f.Close()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
