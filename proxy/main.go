// Command egress is the Cubicle egress proxy: the only way out of a sandbox.
//
//	egress proxy   default-deny HTTP/CONNECT proxy (:3128) plus an admin API (:9090);
//	               with -ca-cert it injects secrets for granted hosts (see mitm.go)
//	egress echo    test fixture: an HTTP(S) server that reports what it received
//
// Sandboxes are identified by source IP, registered by the control API. Every attempt,
// allowed or blocked, becomes an event the control API pulls into the audit log.
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/aws"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "echo" {
		echoMain(os.Args[2:])
		return
	}
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "proxy" {
		args = args[1:]
	}
	fs := flag.NewFlagSet("proxy", flag.ExitOnError)
	listen := fs.String("listen", ":3128", "proxy address (sandboxes)")
	admin := fs.String("admin", ":9090", "admin API address (control API only)")
	priv := fs.String("allow-private-host", "", "comma-separated hosts that may resolve to private addresses (test fixtures only)")
	caCert := fs.String("ca-cert", "", "interception CA certificate (enables secret injection)")
	caKey := fs.String("ca-key", "", "interception CA key")
	secrets := fs.String("secrets-dir", "/secrets", "directory of secret files, one per NAME")
	extra := fs.String("extra-roots", "", "extra upstream roots (PEM), for test fixtures")
	source := fs.String("secrets-source", "file", "file (one file per NAME in -secrets-dir) | aws (Secrets Manager)")
	smPrefix := fs.String("secrets-prefix", "cubicle/egress/", "aws: secret id prefix")
	ttl := fs.Duration("secrets-ttl", 30*time.Second, "aws: cache values this long (rotation lag)")
	fs.Parse(args)
	token := os.Getenv("CUBICLE_PROXY_TOKEN")
	if len(token) < 16 {
		log.Fatal("CUBICLE_PROXY_TOKEN must be set (16+ chars)")
	}
	enc := json.NewEncoder(os.Stdout)
	st := NewState(strings.Split(*priv, ","), func(e Event) { enc.Encode(e) })
	if *caCert != "" {
		in, err := NewInterceptor(*caCert, *caKey, *secrets, *extra)
		if err != nil {
			log.Fatalf("interceptor: %v", err)
		}
		st.mitm = in
		if *source == "aws" {
			cfg := aws.FromEnv()
			in.UseSecretsManager(cfg, *smPrefix, *ttl)
			log.Printf("secret injection on (AWS Secrets Manager %s*, endpoint %q, cache %s)", *smPrefix, cfg.Endpoint, *ttl)
		} else {
			log.Printf("secret injection on (secrets from %s)", *secrets)
		}
	}
	go func() {
		log.Printf("admin on %s", *admin)
		log.Fatal(http.ListenAndServe(*admin, adminRoutes(st, token)))
	}()
	log.Printf("proxy on %s", *listen)
	srv := &http.Server{Addr: *listen, Handler: st, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

// bootID changes on every start. Registrations live in memory, so the control API watches
// it and re-registers every live sandbox after a restart.
var bootID = func() string { b := make([]byte, 8); rand.Read(b); return hex.EncodeToString(b) }()

func adminRoutes(st *State, token string) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /v1/boot", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(bootID)) })
	m.HandleFunc("PUT /v1/sandboxes/{ip}", func(w http.ResponseWriter, r *http.Request) {
		ip, err := netip.ParseAddr(r.PathValue("ip"))
		var p Policy
		if err != nil || json.NewDecoder(r.Body).Decode(&p) != nil || p.Sandbox == "" ||
			(p.Mode != "" && p.Mode != "enforce" && p.Mode != "learn") {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		st.Register(ip.String(), p)
		// The run this registration lives in: the control API's event cursor starts here,
		// so a restart before its first read is still seen.
		w.Header().Set("X-Cubicle-Boot", bootID)
		w.WriteHeader(http.StatusNoContent)
	})
	m.HandleFunc("DELETE /v1/sandboxes/{ip}", func(w http.ResponseWriter, r *http.Request) {
		ip, err := netip.ParseAddr(r.PathValue("ip"))
		if err != nil {
			http.Error(w, "bad ip", http.StatusBadRequest)
			return
		}
		n, ok := st.Revoke(ip.String())
		json.NewEncoder(w).Encode(map[string]any{"found": ok, "closed": n})
	})
	m.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.Atoi(r.URL.Query().Get("after"))
		w.Header().Set("Content-Type", "application/json")
		// Event numbers restart with the proxy: the boot id says which run they belong to.
		w.Header().Set("X-Cubicle-Boot", bootID)
		json.NewEncoder(w).Encode(st.Events(r.URL.Query().Get("sandbox"), after))
	})
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" &&
			subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		m.ServeHTTP(w, r)
	})
}
