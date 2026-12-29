package bot

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vldslvshvchk/The-One-Bot/internal/telegram"
)

func TestConnectWithRetryStopsOn401(t *testing.T) {
	b := New(nil, 1, "test", nil)
	calls := 0
	b.SetRouteSelector(func(_ context.Context) (string, error) {
		calls++
		return "", &telegram.APIError{Code: 401, Description: "Unauthorized"}
	})

	_, err := b.connectWithRetry(context.Background())
	if err == nil {
		t.Fatal("expected error on 401")
	}
	if calls != 1 {
		t.Fatalf("expected 1 call before stopping on 401, got %d", calls)
	}
}

func TestConnectWithRetryRespectsCancel(t *testing.T) {
	b := New(nil, 1, "test", nil)
	b.SetRouteSelector(func(_ context.Context) (string, error) {
		return "", errors.New("network is unreachable")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := b.connectWithRetry(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context deadline exceeded, got %v", err)
	}
}

func TestNextBackoffCapsAt30s(t *testing.T) {
	if got := nextBackoff(5 * time.Second); got != 10*time.Second {
		t.Fatalf("got %s", got)
	}
	if got := nextBackoff(20 * time.Second); got != 30*time.Second {
		t.Fatalf("got %s", got)
	}
}
