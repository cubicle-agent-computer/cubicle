// Command compare puts a baseline and a candidate run side by side (release tests, model
// swaps). Inputs are audit logs, or signed receipts with -pub.
// Usage: compare [-pub key.pem] baseline candidate   (exit 1 on any regression)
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
	flag.Parse()
	if flag.NArg() != 2 {
		fmt.Fprintln(os.Stderr, "usage: compare [-pub key.pem] baseline candidate")
		os.Exit(2)
	}
	res := compare.Compare(load(flag.Arg(0), *pub), load(flag.Arg(1), *pub))
	fmt.Print(res.Text())
	if len(res.Regressions) > 0 {
		os.Exit(1)
	}
}
