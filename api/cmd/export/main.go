// Command export prints a redacted diagnostic export of a session log: allowlisted
// metadata only, with paths and hosts as keyed hashes. It prints to stdout so the
// customer can read exactly what would be sent before sending it.
// Usage: export [-key-file F] log.jsonl > export.json   (a random key is used if none)
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/export"
)

func main() {
	kf := flag.String("key-file", "", "file holding the key for path/host hashes (keep it to match refs later)")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: export [-key-file F] log.jsonl")
		os.Exit(2)
	}
	evs, err := audit.Read(flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "INTEGRITY FAILURE:", err)
		os.Exit(3)
	}
	var key []byte
	if *kf != "" {
		b, err := os.ReadFile(*kf)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		key = []byte(strings.TrimSpace(string(b)))
	} else {
		key = make([]byte, 32)
		rand.Read(key)
		fmt.Fprintln(os.Stderr, "export: random hash key (keep it to match refs back):", hex.EncodeToString(key))
	}
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	e.Encode(export.Redact(evs, key))
}
