// Command policy proposes an egress allowlist from one or more sandbox audit logs
// (Learning mode). Usage: policy .cache/audit/sbx-*.jsonl
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/learn"
)

func main() {
	var sessions [][]audit.Event
	for _, p := range os.Args[1:] {
		evs, err := audit.Read(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "policy: %s: %v\n", p, err)
			os.Exit(1)
		}
		sessions = append(sessions, evs)
	}
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	e.Encode(learn.Propose(sessions...))
}
