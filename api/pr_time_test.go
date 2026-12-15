package main

import (
	"context"
	"testing"
)

type prBackend struct {
	*fsBackend
	reads     int
	unbounded bool
}

func (b *prBackend) Snapshot(ctx context.Context, pod string) (map[string]FileInfo, error) {
	b.reads++
	if _, ok := ctx.Deadline(); !ok {
		b.unbounded = true
	}
	return b.fsBackend.Snapshot(ctx, pod)
}
func TestPRDeadline(t *testing.T) {
	b := &prBackend{fsBackend: &fsBackend{check: pagesCheck}}
	_, do := reviewServer(t, b)
	body, _ := request(t, revB, policyJSON)
	code, _ := do(body, nil)
	if b.unbounded {
		t.Errorf("review HTTP %d, %d snapshots, post-check snapshot lacks a deadline", code, b.reads)
	}
}
