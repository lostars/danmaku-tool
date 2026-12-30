package dandan

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"danmaku-tool/internal/config"
)

func TestCacheMiddlewareSingleflightSharesFullResponse(t *testing.T) {
	cache, err := NewDanmakuCache(&config.DandanConfig{
		CacheTimeout: 60,
		Timeout:      10,
	})
	if err != nil {
		t.Fatalf("NewDanmakuCache: %v", err)
	}
	defer func() { _ = cache.Close() }()

	const payload = `{"count":1,"comments":[{"cid":1,"p":"1.00,1,16777215,0","m":"hi"}]}`
	var backendCalls atomic.Int32

	handler := cache.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backendCalls.Add(1)
		time.Sleep(80 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	}))

	const concurrency = 10
	var wg sync.WaitGroup
	wg.Add(concurrency)
	for range concurrency {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/tok/comment/42?chConvert=1", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Errorf("got status %d, want 200", rec.Code)
			}
			if rec.Body.String() != payload {
				t.Errorf("got body %q, want %q", rec.Body.String(), payload)
			}
		}()
	}
	wg.Wait()

	if calls := backendCalls.Load(); calls != 1 {
		t.Fatalf("expected 1 backend call via singleflight, got %d", calls)
	}

	// Verify waiter map is cleaned up completely (no memory leak)
	cache.waiterMu.Lock()
	remaining := len(cache.waiters)
	cache.waiterMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected 0 remaining waiter entries, got %d", remaining)
	}
}

func TestCacheMiddlewareMaxWaitersLimit(t *testing.T) {
	cache, err := NewDanmakuCache(&config.DandanConfig{
		CacheTimeout: 60,
		Timeout:      10,
	})
	if err != nil {
		t.Fatalf("NewDanmakuCache: %v", err)
	}
	defer func() { _ = cache.Close() }()
	cache.maxWaiters = 2

	gate := make(chan struct{})
	handler := cache.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-gate
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))

	var (
		wg            sync.WaitGroup
		tooManyCounts atomic.Int32
		okCounts      atomic.Int32
	)
	const total = 5
	wg.Add(total)
	for range total {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/tok/search/anime?keyword=test", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusTooManyRequests:
				tooManyCounts.Add(1)
			case http.StatusOK:
				okCounts.Add(1)
			}
		}()
	}

	time.Sleep(50 * time.Millisecond)
	close(gate)
	wg.Wait()

	if tooManyCounts.Load() < 1 {
		t.Fatalf("expected at least one 429 response, got 0 (ok=%d)", okCounts.Load())
	}
	if okCounts.Load() != 2 {
		t.Fatalf("expected 2 OK responses, got %d", okCounts.Load())
	}
}

func TestCacheMiddlewareDisabledBypass(t *testing.T) {
	cache, err := NewDanmakuCache(&config.DandanConfig{CacheTimeout: 0})
	if err != nil {
		t.Fatalf("NewDanmakuCache: %v", err)
	}
	var calls atomic.Int32
	handler := cache.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))

	for range 3 {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tok/comment/1", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("got status %d, want 200", rec.Code)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 3 calls when cache disabled, got %d", calls.Load())
	}
}

func TestCacheKeyCanonicalJSON(t *testing.T) {
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/tok/match?b=2&a=1", bytes.NewBufferString(`{"fileName":"a.mp4","videoDuration":120}`))
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/tok/match?a=1&b=2", bytes.NewBufferString(`{ "videoDuration": 120, "fileName": "a.mp4" }`))

	k1, _ := cacheKeyAndBody(req1)
	k2, _ := cacheKeyAndBody(req2)
	if k1 != k2 {
		t.Fatalf("expected identical cache keys for equivalent JSON/query: %s vs %s", k1, k2)
	}
}

func TestCacheMiddlewareRecoversFromPanic(t *testing.T) {
	cache, err := NewDanmakuCache(&config.DandanConfig{
		CacheTimeout: 60,
		Timeout:      10,
	})
	if err != nil {
		t.Fatalf("NewDanmakuCache: %v", err)
	}
	defer func() { _ = cache.Close() }()

	var calls atomic.Int32
	handler := cache.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		panic("simulated downstream panic")
	}))

	const concurrency = 5
	var wg sync.WaitGroup
	wg.Add(concurrency)
	for range concurrency {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/tok/comment/999", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusInternalServerError {
				t.Errorf("got status %d, want 500", rec.Code)
			}
		}()
	}
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("expected 1 backend call, got %d", calls.Load())
	}

	// Ensure 500 panic response was NOT cached
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tok/comment/999", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if calls.Load() != 2 {
		t.Fatalf("expected panic response not to be cached, calls=%d", calls.Load())
	}
}

func BenchmarkCacheKeyGET(b *testing.B) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tok/comment/12345?chConvert=1&withRelated=true", nil)
	for b.Loop() {
		_, _ = cacheKeyAndBody(req)
	}
}
