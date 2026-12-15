package main

// Coverage for the PR #44 review fix beyond the reproduction in pr_time_test.go:
// cancellation and the review slot.

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"
)

// stallBackend's file lists after the baseline hang until their context ends.
type stallBackend struct {
	*fsBackend
	mu    sync.Mutex
	stall bool
	calls int
	errs  []error
}

func (b *stallBackend) Snapshot(ctx context.Context, pod string) (map[string]FileInfo, error) {
	b.mu.Lock()
	b.calls++
	stall := b.stall && b.calls > 1
	b.mu.Unlock()
	if !stall {
		return b.fsBackend.Snapshot(ctx, pod)
	}
	<-ctx.Done()
	b.mu.Lock()
	b.errs = append(b.errs, ctx.Err())
	b.mu.Unlock()
	return nil, ctx.Err()
}

// #44: a stalled post-check file list ends with the review's deadline, the sandbox is
// released once, and the next review gets the slot.
func TestPRReviewStalledSnapshot(t *testing.T) {
	b := &stallBackend{fsBackend: &fsBackend{check: pagesCheck}, stall: true}
	s, do := reviewServer(t, b)
	s.review.totalTimeout = 200 * time.Millisecond
	body, _ := request(t, revB, policyJSON)
	done := make(chan int, 1)
	go func() { c, _ := do(body, nil); done <- c }()
	select {
	case c := <-done:
		b.mu.Lock()
		errs := b.errs
		b.mu.Unlock()
		if c != http.StatusBadGateway || len(errs) != 1 || !errors.Is(errs[0], context.DeadlineExceeded) || b.released != 1 {
			t.Fatalf("stalled review: %d, snapshot errors %v, released %d", c, errs, b.released)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled snapshot was not canceled")
	}
	b.mu.Lock()
	b.stall = false
	b.mu.Unlock()
	s.review.totalTimeout = 10 * time.Second
	if c, out := do(body, nil); c != 200 || b.released != 2 {
		t.Fatalf("next review: %d %s, released %d", c, out, b.released)
	}
}
