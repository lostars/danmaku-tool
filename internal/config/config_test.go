package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndIndexes(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	content := `
debug: true
save-path: "/tmp/dm"
dandan:
  cache-timeout: 600
  mode: "real_time"
  timeout: 30
server:
  port: 8089
  tokens:
    - "tok-a"
    - "tok-b"
tokenizer:
  title-match-list:
    - title: "伍六七之记忆碎片"
      replacement: "刺客伍六七第五季"
      platform: "bilibili"
  year-match-list:
    - title: "吞噬星空"
      season: 1
      year: 2020
    - title: "吞噬星空"
      season: 2
      year: 2021
    - title: "吞噬星空"
      year: 2019
platforms:
  - name: "bilibili"
    priority: 10
    max-worker: 4
  - name: "tencent"
    priority: -1
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.ConfPath != cfgPath {
		t.Fatalf("unexpected ConfPath: %s", cfg.ConfPath)
	}
	if cfg.Timezone == "" {
		t.Fatalf("expected default timezone")
	}

	if !cfg.ValidToken("tok-a") || !cfg.ValidToken("tok-b") || cfg.ValidToken("tok-c") {
		t.Fatalf("token lookup mismatch")
	}

	bili := cfg.GetPlatformConfig("bilibili")
	if bili == nil || bili.Priority != 10 || bili.Disabled() {
		t.Fatalf("unexpected bilibili config: %+v", bili)
	}
	qq := cfg.GetPlatformConfig("tencent")
	if qq == nil || !qq.Disabled() {
		t.Fatalf("expected tencent disabled: %+v", qq)
	}
	if cfg.GetPlatformConfig("unknown") != nil {
		t.Fatalf("expected nil for unknown platform")
	}

	if r := cfg.MatchTitleRule("伍六七之记忆碎片", "bilibili"); r == nil || r.Replacement != "刺客伍六七第五季" {
		t.Fatalf("unexpected title rule: %+v", r)
	}
	if y := cfg.MatchYearRule("吞噬星空", 1); y == nil || y.Year != 2020 || y.Season == nil || *y.Season != 1 {
		t.Fatalf("unexpected year rule for season 1: %+v", y)
	}
	if y := cfg.MatchYearRule("吞噬星空", 2); y == nil || y.Year != 2021 || y.Season == nil || *y.Season != 2 {
		t.Fatalf("unexpected year rule for season 2: %+v", y)
	}
	if y := cfg.MatchYearRule("吞噬星空", 3); y == nil || y.Year != 2019 || y.Season != nil {
		t.Fatalf("unexpected fallback year rule for season 3: %+v", y)
	}
}

func TestLoadFromEnv(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "env.yaml")
	if err := os.WriteFile(cfgPath, []byte("debug: false\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv(configPathEnv, cfgPath)

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load from env failed: %v", err)
	}
	if cfg.ConfPath != cfgPath {
		t.Fatalf("got ConfPath %q, want %q", cfg.ConfPath, cfgPath)
	}
}

func TestLoadMissingExplicitPath(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err == nil {
		t.Fatalf("expected error for missing explicit config path")
	}
}
