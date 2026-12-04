package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"time"
)

// echoMain is a test fixture: it reports the Authorization header it received (and its
// hash, so a test can prove the real secret arrived without the agent ever seeing it),
// and /slow holds a connection open so Revoke has something live to cut.
func echoMain(args []string) {
	fs := flag.NewFlagSet("echo", flag.ExitOnError)
	httpAddr := fs.String("http", ":8080", "plain HTTP address")
	httpsAddr := fs.String("https", ":8443", "HTTPS address")
	cert := fs.String("cert", "", "TLS certificate (PEM)")
	key := fs.String("key", "", "TLS key (PEM)")
	fs.Parse(args)
	m := http.NewServeMux()
	m.HandleFunc("/headers", func(w http.ResponseWriter, r *http.Request) {
		a := r.Header.Get("Authorization")
		h := sha256.Sum256([]byte(a))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Echo-Authorization", a)
		json.NewEncoder(w).Encode(map[string]string{"authorization": a, "authorization_sha256": hex.EncodeToString(h[:])})
	})
	m.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		f, _ := w.(http.Flusher)
		for i := 0; i < 120; i++ {
			if _, err := w.Write([]byte(".")); err != nil {
				return
			}
			if f != nil {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
	})
	m.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	if *cert != "" {
		go func() { log.Fatal(http.ListenAndServeTLS(*httpsAddr, *cert, *key, m)) }()
	}
	log.Fatal(http.ListenAndServe(*httpAddr, m))
}
