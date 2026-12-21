package main

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

func TestStartupDatabasePing(t *testing.T) {
	refused := &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	denied := errors.New("access denied")
	for _, tc := range []struct {
		first error
		calls int
		want  error
	}{{refused, 2, nil}, {denied, 1, denied}, {nil, 1, nil}} {
		calls := 0
		err := waitForDatabase(context.Background(), func(context.Context) error {
			calls++
			if calls == 1 {
				return tc.first
			}
			return nil
		}, 0)
		if calls != tc.calls || err != tc.want {
			t.Fatalf("first=%v calls=%d err=%v", tc.first, calls, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := waitForDatabase(ctx, func(context.Context) error { return refused }, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
}
