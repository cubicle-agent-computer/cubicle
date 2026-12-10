// Command replay renders a sandbox audit log as a self-contained HTML timeline.
// Usage: replay [-claim TEXT] log.jsonl > replay.html
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/replay"
)

func main() {
	claim := flag.String("claim", "", "the agent's own summary")
	flag.Parse()
	evs, err := audit.Read(flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "INTEGRITY FAILURE:", err)
		os.Exit(3)
	}
	if err := replay.Render(os.Stdout, evs, *claim); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
