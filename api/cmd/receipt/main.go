// Command receipt builds, signs and verifies Cubicle receipts.
//
//	receipt [-claim TEXT] [-format text|markdown|json] log.jsonl   receipt for an audit log
//	receipt sign -key key.pem [-pq-key mldsa.pem] [-claim TEXT] log.jsonl > receipt.json   signed (DSSE) receipt
//	receipt verify -pub bundle.pem [-format text|markdown|json] receipt.json   (bundle: P-384 key, plus ML-DSA-65 key if any)
//	receipt pubkey -key key.pem [-pq-key mldsa.pem] > bundle.pem
//
// Exit codes: 0 VERIFIED, 1 UNVERIFIED or FLAGGED, 2 usage, 3 integrity or signature failure.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

func die(code int, msg ...any) {
	fmt.Fprintln(os.Stderr, msg...)
	os.Exit(code)
}

func main() {
	mode := "show"
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "sign" || args[0] == "verify" || args[0] == "pubkey") {
		mode, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(mode, flag.ExitOnError)
	claim := fs.String("claim", "", "the agent's own summary, checked against the record")
	format := fs.String("format", "text", "text | markdown | json")
	key := fs.String("key", "", "sign: P-384 private key (PKCS#8 PEM; created if missing)")
	pub := fs.String("pub", "", "verify: public key bundle (PEM: P-384, and ML-DSA-65 to require it)")
	pqKey := fs.String("pq-key", "", "sign/pubkey: ML-DSA-65 private key (PKCS#8 PEM; created if missing)")
	replay := fs.String("replay-url", "", "link to the session's Replay")
	fs.Parse(args)
	keys := func() receipt.Keys {
		k, err := receipt.LoadOrCreateKey(*key)
		if err != nil {
			die(2, err)
		}
		ks := receipt.Keys{EC: k}
		if *pqKey != "" {
			if ks.PQ, err = receipt.LoadOrCreatePQKey(*pqKey); err != nil {
				die(2, err)
			}
		}
		return ks
	}
	if mode == "pubkey" {
		os.Stdout.Write(receipt.PublicPEM(keys().Public()))
		return
	}
	if fs.NArg() != 1 {
		die(2, "usage: receipt [sign -key K | verify -pub P] [-claim TEXT] [-format F] <file>")
	}
	var r receipt.Receipt
	switch mode {
	case "verify":
		b, err := os.ReadFile(*pub)
		if err != nil {
			die(2, err)
		}
		pk, err := receipt.ParsePublicPEM(b)
		if err != nil {
			die(2, err)
		}
		var env receipt.Envelope
		if b, err = os.ReadFile(fs.Arg(0)); err != nil || json.Unmarshal(b, &env) != nil {
			die(3, "SIGNATURE FAILURE: not a receipt envelope:", fs.Arg(0))
		}
		if r, err = receipt.Verify(env, pk); err != nil {
			die(3, "SIGNATURE FAILURE:", err)
		}
	default:
		evs, err := audit.Read(fs.Arg(0))
		if err != nil {
			die(3, "INTEGRITY FAILURE:", err)
		}
		r = receipt.Build(evs, *claim)
		if *replay != "" {
			r.ReplayURL = *replay
		}
		if mode == "sign" {
			env, err := receipt.Sign(r, keys())
			if err != nil {
				die(2, err)
			}
			json.NewEncoder(os.Stdout).Encode(env)
			return
		}
	}
	switch *format {
	case "markdown":
		fmt.Print(r.Markdown())
	case "json":
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		e.Encode(r)
	default:
		fmt.Print(r.Text())
	}
	if r.Verdict != receipt.Verified {
		os.Exit(1)
	}
}
