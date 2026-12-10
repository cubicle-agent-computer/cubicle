// Command accept is the customer-side acceptance runner for CI. It sends the customer's
// manifest to the control API, which runs it (as Cubicle, not the agent) on the sandbox's
// final tree, then verifies the signed receipt against a pinned public key.
//
//	accept -url http://127.0.0.1:8787 -sandbox sbx-1 -manifest .cubicle.json -pub receipt-key.pem -o receipt.json
//
// Env: CUBICLE_API_KEY. Exit codes: 0 VERIFIED, 1 not verified, 2 usage or API error, 3 bad signature.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

func die(code int, msg ...any) {
	fmt.Fprintln(os.Stderr, msg...)
	os.Exit(code)
}

func main() {
	base := flag.String("url", "http://127.0.0.1:8787", "control API")
	sbx := flag.String("sandbox", "", "sandbox id")
	man := flag.String("manifest", ".cubicle.json", "acceptance manifest (JSON; also valid YAML)")
	pub := flag.String("pub", "", "pinned receipt public key (PEM)")
	claim := flag.String("claim", "", "the agent's summary, checked against the record")
	out := flag.String("o", "receipt.json", "where to write the signed receipt")
	flag.Parse()
	if *sbx == "" || *pub == "" {
		die(2, "usage: accept -sandbox ID -pub KEY.pem [-manifest F] [-url U] [-o receipt.json]")
	}
	pb, err := os.ReadFile(*pub)
	if err != nil {
		die(2, err)
	}
	pk, err := receipt.ParsePublicPEM(pb)
	if err != nil {
		die(2, err)
	}
	mb, err := os.ReadFile(*man)
	if err != nil {
		die(2, err)
	}
	u := fmt.Sprintf("%s/sandboxes/%s/accept?format=signed&claim=%s", *base, url.PathEscape(*sbx), url.QueryEscape(*claim))
	req, _ := http.NewRequest("POST", u, bytes.NewReader(mb))
	req.Header.Set("X-API-Key", os.Getenv("CUBICLE_API_KEY"))
	resp, err := (&http.Client{Timeout: 20 * time.Minute}).Do(req)
	if err != nil {
		die(2, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		die(2, "accept:", resp.Status, string(body))
	}
	var env receipt.Envelope
	if json.Unmarshal(body, &env) != nil {
		die(3, "SIGNATURE FAILURE: response is not a receipt envelope")
	}
	r, err := receipt.Verify(env, pk)
	if err != nil {
		die(3, "SIGNATURE FAILURE:", err)
	}
	if err := os.WriteFile(*out, body, 0o644); err != nil {
		die(2, err)
	}
	fmt.Print(r.Text())
	if r.Verdict != receipt.Verified {
		os.Exit(1)
	}
}
