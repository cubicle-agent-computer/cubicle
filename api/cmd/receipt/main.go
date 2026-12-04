// Command receipt prints the receipt for a sandbox audit log.
// Usage: receipt [-claim "agent's summary"] <sandbox.jsonl>
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/DattDixit/cubicle/api/audit"
	"github.com/DattDixit/cubicle/api/receipt"
)

func main() {
	claim := flag.String("claim", "", "the agent's own summary, checked against the record")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: receipt [-claim TEXT] <sandbox.jsonl>")
		os.Exit(2)
	}
	evs, err := audit.Read(flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "INTEGRITY FAILURE:", err)
		os.Exit(3)
	}
	r := receipt.Build(evs, *claim)
	fmt.Print(r.Text())
	if r.Verdict != receipt.Verified {
		os.Exit(1)
	}
}
