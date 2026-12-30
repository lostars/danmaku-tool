package service

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/danmaku"
)

func TestRealTimeServiceSaveLoadAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.DanmakuConfig{
		ConfPath: filepath.Join(dir, "config.yaml"),
	}
	cfg.BuildIndexes()

	mgr := danmaku.NewManager(cfg)
	svc, err := NewRealTimeService(cfg, mgr, NewConverter())
	if err != nil {
		t.Fatalf("NewRealTimeService: %v", err)
	}

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id := svc.getGlobalID("bilibili", "ss100", "ep"+string(rune('0'+n%5)))
			p, ss, ep, ok := svc.decodeGlobalID(id)
			if !ok || p != "bilibili" || ss != "ss100" || ep == "" {
				t.Errorf("decode failed for id=%d: %q %q %q %v", id, p, ss, ep, ok)
			}
		}(i)
	}
	wg.Wait()

	if err := svc.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Reload into fresh service instance and verify persistence
	svc2, err := NewRealTimeService(cfg, mgr, NewConverter())
	if err != nil {
		t.Fatalf("reload NewRealTimeService: %v", err)
	}
	id1 := svc.getGlobalID("bilibili", "ss100", "ep0")
	id2 := svc2.getGlobalID("bilibili", "ss100", "ep0")
	if id1 != id2 {
		t.Fatalf("ID mismatch after reload: %d vs %d", id1, id2)
	}
}

func TestGobBackwardCompatibilityWithExistingDataFile(t *testing.T) {
	existing := filepath.Join("..", "..", "bin", "data.gob.gz")
	if _, err := os.Stat(existing); err != nil {
		t.Skip("bin/data.gob.gz not present")
	}

	// Copy to temp dir so we never touch the workspace file
	raw, err := os.ReadFile(existing)
	if err != nil {
		t.Fatalf("read existing data.gob.gz: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, localCacheFile), raw, 0o600); err != nil {
		t.Fatalf("copy data.gob.gz: %v", err)
	}

	cfg := &config.DanmakuConfig{ConfPath: filepath.Join(dir, "config.yaml")}
	svc, err := NewRealTimeService(cfg, danmaku.NewManager(cfg), NewConverter())
	if err != nil {
		t.Fatalf("failed to load existing bin/data.gob.gz: %v", err)
	}
	if svc.idAllocator < 1 {
		t.Fatalf("unexpected idAllocator: %d", svc.idAllocator)
	}
}
