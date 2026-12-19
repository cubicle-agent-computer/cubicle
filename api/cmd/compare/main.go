// Command compare puts a baseline and a candidate run side by side (release tests, model
// swaps). Inputs are audit logs, or signed receipts with -pub.
// Usage: compare [-pub key.pem] [-require-acceptance] baseline candidate   (exit 1 on any regression)
//
// Release callers should pass -require-acceptance: without it, two runs with no acceptance
// manifest are compared on their own logs only (observational). "No regressions" never means
// the candidate passes: check its own receipt too.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/compare"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

func load(p, pub string) receipt.Receipt {
	if pub != "" {
		kb, err := os.ReadFile(pub)
		check(err, 2)
		k, err := receipt.ParsePublicPEM(kb)
		check(err, 2)
		b, err := os.ReadFile(p)
		check(err, 2)
		var env receipt.Envelope
		check(json.Unmarshal(b, &env), 3)
		r, err := receipt.Verify(env, k)
		check(err, 3)
		return r
	}
	evs, err := audit.Read(p)
	check(err, 3)
	return receipt.Build(evs, "")
}

func check(err error, code int) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "compare:", err)
		os.Exit(code)
	}
}

func main() {
	pub := flag.String("pub", "", "inputs are signed receipts; verify them with this public key")
	reqAcc := flag.Bool("require-acceptance", false, "fail unless both runs have an acceptance manifest (use for release decisions)")
	flag.Parse()
	if flag.NArg() != 2 {
		fmt.Fprintln(os.Stderr, "usage: compare [-pub key.pem] [-require-acceptance] baseline candidate")
		os.Exit(2)
	}
	res := compare.CompareWith(load(flag.Arg(0), *pub), load(flag.Arg(1), *pub), compare.Options{RequireAcceptance: *reqAcc})
	fmt.Print(res.Text())
	if len(res.Regressions) > 0 {
		os.Exit(1)
	}
}
