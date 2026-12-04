package audit

import (
	"os"
	"strings"
	"sync"
	"testing"
)

func TestChainAndTamper(t *testing.T) {
	r, _ := NewRecorder(t.TempDir())
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ { // parallel writers: no event lost, chain stays valid
		wg.Add(1)
		go func() { defer wg.Done(); r.Record("s", Event{Type: "exec", Command: "true"}) }()
	}
	wg.Wait()
	evs, err := Read(r.Path("s"))
	if err != nil || len(evs) != 50 {
		t.Fatalf("got %d events, err %v; want 50, nil", len(evs), err)
	}
	b, _ := os.ReadFile(r.Path("s"))
	os.WriteFile(r.Path("s"), []byte(strings.Replace(string(b), `"command":"true"`, `"command":"rm -rf /"`, 1)), 0o644)
	if _, err := Read(r.Path("s")); err == nil {
		t.Fatal("edited log should fail the chain check")
	}
}
