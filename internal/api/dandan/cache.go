package dandan

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/dgraph-io/ristretto/v2"
	"golang.org/x/sync/singleflight"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/utils"
	"danmaku-tool/internal/web"
)

const (
	dandanAPICacheC   = "dandan_api_cache"
	defaultMaxWaiters = 10
	defaultSFTimeout  = 60
	cacheNumCounters  = 1e6     // ~100k items tracked, ~8MB idle overhead
	cacheMaxCostBytes = 1 << 29 // 512MB
	cacheBufferItems  = 64
)

type cachedResponse struct {
	status int
	body   []byte
}

type DanmakuCache struct {
	cfg        *config.DandanConfig
	cache      *ristretto.Cache[string, []byte]
	g          singleflight.Group
	waiterMu   sync.Mutex
	waiters    map[string]int32
	maxWaiters int32
}

func NewDanmakuCache(cfg *config.DandanConfig) (*DanmakuCache, error) {
	dc := &DanmakuCache{
		cfg:        cfg,
		waiters:    make(map[string]int32),
		maxWaiters: defaultMaxWaiters,
	}
	if cfg == nil || cfg.CacheTimeout <= 0 {
		utils.InfoLog(dandanAPICacheC, "ristretto cache disabled")
		return dc, nil
	}
	c, err := ristretto.NewCache(&ristretto.Config[string, []byte]{
		NumCounters: cacheNumCounters,
		MaxCost:     cacheMaxCostBytes,
		BufferItems: cacheBufferItems,
	})
	if err != nil {
		return nil, err
	}
	dc.cache = c
	return dc, nil
}

func (d *DanmakuCache) Close() error {
	if d != nil && d.cache != nil {
		d.cache.Close()
	}
	return nil
}

func (d *DanmakuCache) acquireWaiter(key string) bool {
	d.waiterMu.Lock()
	defer d.waiterMu.Unlock()
	if d.waiters[key] >= d.maxWaiters {
		return false
	}
	d.waiters[key]++
	return true
}

func (d *DanmakuCache) releaseWaiter(key string) {
	d.waiterMu.Lock()
	defer d.waiterMu.Unlock()
	if n := d.waiters[key]; n <= 1 {
		delete(d.waiters, key)
	} else {
		d.waiters[key] = n - 1
	}
}

func (d *DanmakuCache) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d == nil || d.cache == nil {
			next.ServeHTTP(w, r)
			return
		}

		key, bodyBytes := cacheKeyAndBody(r)
		if cachedData, found := d.cache.Get(key); found {
			w.Header().Set("Cache-Control", "max-age="+strconv.Itoa(d.cfg.CacheTimeout))
			if _, err := w.Write(cachedData); err != nil {
				utils.ErrorLog(dandanAPICacheC, "write cache error", "error", err)
			}
			utils.DebugLog(dandanAPICacheC, "cache loaded", "cacheKey", key)
			return
		}

		// 检查最大实际并发
		if !d.acquireWaiter(key) {
			utils.WarnLog(dandanAPICacheC, "max waiting exceeds limit", "path", r.URL.Path, "cacheKey", key)
			web.ResponseJSON(w, http.StatusTooManyRequests, map[string]string{"message": "too many requests"})
			return
		}
		defer d.releaseWaiter(key)

		// 使用 singleflight 合并相同并发查询，所有等待方共享最终状态码和响应体
		sfBaseCtx := context.WithoutCancel(r.Context())
		ch := d.g.DoChan(key, func() (val any, err error) {
			defer func() {
				if recVal := recover(); recVal != nil {
					utils.ErrorLog(dandanAPICacheC, "panic recovered in singleflight",
						"path", r.URL.Path,
						"cacheKey", key,
						"panic", recVal,
						"stack", string(debug.Stack()),
					)
					val = &cachedResponse{
						status: http.StatusInternalServerError,
						body:   []byte(`{"status":500,"message":"internal server error"}`),
					}
					err = nil
				}
			}()

			timeoutSec := d.cfg.Timeout
			if timeoutSec <= 0 {
				timeoutSec = defaultSFTimeout
			}
			sfCtx, cancel := context.WithTimeout(sfBaseCtx, time.Duration(timeoutSec)*time.Second)
			defer cancel()

			sfReq := r.Clone(sfCtx)
			if len(bodyBytes) > 0 {
				sfReq.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			}

			rec := &bufferedResponseWriter{
				header: make(http.Header),
				status: http.StatusOK,
			}
			next.ServeHTTP(rec, sfReq)

			respBody := bytes.Clone(rec.body.Bytes())
			if rec.status == http.StatusOK {
				cacheDuration := time.Duration(d.cfg.CacheTimeout) * time.Second
				if success := d.cache.SetWithTTL(key, respBody, int64(len(respBody)), cacheDuration); !success {
					utils.ErrorLog(dandanAPICacheC, "cache set failed", "path", r.URL.Path, "cacheKey", key)
				}
			}
			return &cachedResponse{
				status: rec.status,
				body:   respBody,
			}, nil
		})

		select {
		case <-r.Context().Done():
			return
		case res := <-ch:
			if res.Shared {
				utils.DebugLog(dandanAPICacheC, "cache key shared", "path", r.URL.Path, "cacheKey", key)
			}
			resp, ok := res.Val.(*cachedResponse)
			if !ok || resp == nil {
				return
			}
			w.WriteHeader(resp.status)
			if _, err := w.Write(resp.body); err != nil {
				utils.ErrorLog(dandanAPICacheC, "write response error", "error", err)
			}
		}
	})
}

func cacheKeyAndBody(r *http.Request) (string, []byte) {
	var bodyBytes []byte
	if cached, ok := web.RequestBodyFromContext(r.Context()); ok {
		bodyBytes = cached
	} else if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Body != nil {
		bodyBytes, _ = io.ReadAll(io.LimitReader(r.Body, web.MaxRequestBodyBytes))
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}

	h := md5.New()
	_, _ = h.Write([]byte(r.Method))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(r.URL.Path))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(r.URL.Query().Encode()))
	if len(bodyBytes) > 0 {
		_, _ = h.Write([]byte{0})
		var parsed any
		if json.Unmarshal(bodyBytes, &parsed) == nil {
			if canonical, err := json.Marshal(parsed); err == nil {
				_, _ = h.Write(canonical)
			} else {
				_, _ = h.Write(bodyBytes)
			}
		} else {
			_, _ = h.Write(bodyBytes)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), bodyBytes
}

type bufferedResponseWriter struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func (b *bufferedResponseWriter) Header() http.Header {
	return b.header
}

func (b *bufferedResponseWriter) WriteHeader(status int) {
	if !b.wroteHeader {
		b.wroteHeader = true
		b.status = status
	}
}

func (b *bufferedResponseWriter) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	return b.body.Write(p)
}
