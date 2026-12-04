// Command api is the Cubicle control API v0: create / exec / read-file / write-file / destroy.
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"sync"
	"time"
)

type Server struct {
	kube Kube
	key  string
	mu   sync.Mutex
	pods map[string]string // sandbox id -> pod
}

func main() {
	key := os.Getenv("CUBICLE_API_KEY")
	if key == "" {
		log.Fatal("CUBICLE_API_KEY must be set")
	}
	addr := os.Getenv("CUBICLE_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8787"
	}
	s := &Server{kube: Kube{Namespace: "cubicle-sandboxes", Pool: "python-pool"}, key: key, pods: map[string]string{}}
	log.Printf("cubicle api listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, s.routes()))
}

func (s *Server) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /sandboxes", s.create)
	m.HandleFunc("POST /sandboxes/{id}/exec", s.exec)
	m.HandleFunc("PUT /sandboxes/{id}/files", s.writeFile)
	m.HandleFunc("GET /sandboxes/{id}/files", s.readFile)
	m.HandleFunc("DELETE /sandboxes/{id}", s.destroy)
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	return s.auth(m)
}

// auth is a stub: one shared key in a header. SSO comes later.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-API-Key")), []byte(s.key)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	reply(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) pod(w http.ResponseWriter, r *http.Request) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pods[r.PathValue("id")]
	if !ok {
		reply(w, http.StatusNotFound, map[string]string{"error": "no such sandbox"})
	}
	return p, ok
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	b := make([]byte, 4)
	rand.Read(b)
	id := "sbx-" + hex.EncodeToString(b)
	start := time.Now()
	pod, err := s.kube.Claim(ctx, id)
	if err != nil {
		s.kube.Release(context.Background(), id)
		fail(w, http.StatusInternalServerError, err)
		return
	}
	claimed := time.Since(start)
	if err := s.kube.WaitIsolated(ctx, pod); err != nil { // never hand out an unisolated sandbox
		s.kube.Release(context.Background(), id)
		fail(w, http.StatusInternalServerError, err)
		return
	}
	s.mu.Lock()
	s.pods[id] = pod
	s.mu.Unlock()
	reply(w, http.StatusCreated, map[string]any{
		"id": id, "claim_ms": claimed.Milliseconds(), "ready_ms": time.Since(start).Milliseconds(),
	})
}

func (s *Server) exec(w http.ResponseWriter, r *http.Request) {
	pod, ok := s.pod(w, r)
	if !ok {
		return
	}
	var req struct {
		Cmd     string `json:"cmd"`
		Timeout int    `json:"timeout_s"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Cmd == "" {
		reply(w, http.StatusBadRequest, map[string]string{"error": `body must be {"cmd": "..."}`})
		return
	}
	if req.Timeout <= 0 || req.Timeout > 600 {
		req.Timeout = 60
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(req.Timeout)*time.Second)
	defer cancel()
	res, err := s.kube.Exec(ctx, pod, req.Cmd)
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	reply(w, http.StatusOK, res)
}

func (s *Server) writeFile(w http.ResponseWriter, r *http.Request) {
	pod, ok := s.pod(w, r)
	if !ok {
		return
	}
	res, err := s.kube.WriteFile(r.Context(), pod, r.URL.Query().Get("path"), http.MaxBytesReader(w, r.Body, 32<<20))
	if err != nil || res.ExitCode != 0 {
		reply(w, http.StatusBadGateway, map[string]any{"error": "write failed", "stderr": res.Stderr})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) readFile(w http.ResponseWriter, r *http.Request) {
	pod, ok := s.pod(w, r)
	if !ok {
		return
	}
	res, err := s.kube.ReadFile(r.Context(), pod, r.URL.Query().Get("path"))
	if err != nil || res.ExitCode != 0 {
		reply(w, http.StatusNotFound, map[string]any{"error": "read failed", "stderr": res.Stderr})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write([]byte(res.Stdout))
}

func (s *Server) destroy(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.pod(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	if err := s.kube.Release(r.Context(), id); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	s.mu.Lock()
	delete(s.pods, id)
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}
