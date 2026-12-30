package danmaku

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestFetchSegmentsSuccessAndErrorCallback(t *testing.T) {
	items := []int{1, 2, 3, 4, 5}
	var errCount atomic.Int32

	got := FetchSegments(t.Context(), 3, items, func(_ context.Context, item int) ([]*StandardDanmaku, error) {
		if item == 3 {
			return nil, errors.New("segment failed")
		}
		return []*StandardDanmaku{
			{OffsetMills: int64(item * 1000), Content: "msg"},
		}, nil
	}, func(_ int, _ error) {
		errCount.Add(1)
	})

	if len(got) != 4 {
		t.Fatalf("got %d danmaku, want 4", len(got))
	}
	if errCount.Load() != 1 {
		t.Fatalf("got %d errors, want 1", errCount.Load())
	}
}

func TestFetchSegmentsRespectsContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	items := make([]int, 100)
	for i := range items {
		items[i] = i + 1
	}

	var started atomic.Int32
	done := make(chan []*StandardDanmaku, 1)
	go func() {
		done <- FetchSegments(ctx, 2, items, func(ctx context.Context, _ int) ([]*StandardDanmaku, error) {
			if started.Add(1) == 2 {
				cancel()
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(50 * time.Millisecond):
				return []*StandardDanmaku{{Content: "ok"}}, nil
			}
		}, nil)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("FetchSegments did not stop promptly after context cancellation")
	}

	if n := started.Load(); n > 10 {
		t.Fatalf("expected early stop after cancel, started=%d", n)
	}
}
