package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// Version is injected at build time via -ldflags.
var Version string

const (
	configPathEnv   = "DANMAKU_TOOL_CONFIG"
	timeZoneEnv     = "TZ"
	defaultTimezone = "Asia/Shanghai"
)

// Load reads and parses the YAML configuration file and builds O(1) lookup indexes.
func Load(path string) (*DanmakuConfig, error) {
	data, resolvedPath, err := readConfigFile(path)
	if err != nil {
		return nil, err
	}

	var cfg DanmakuConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", resolvedPath, err)
	}
	cfg.ConfPath = resolvedPath

	if cfg.Timezone == "" {
		if tz := os.Getenv(timeZoneEnv); tz != "" {
			cfg.Timezone = tz
		} else {
			cfg.Timezone = defaultTimezone
		}
	}

	if cfg.DanDan.DisableAuth {
		fmt.Println("dandan API authentication is DISABLED!!!")
	}

	cfg.BuildIndexes()
	return &cfg, nil
}

// BuildIndexes builds internal O(1) lookup maps from slices in the config.
func (c *DanmakuConfig) BuildIndexes() {
	c.platformMap = make(map[string]*PlatformConfig, len(c.Platforms))
	for i := range c.Platforms {
		c.platformMap[c.Platforms[i].Name] = &c.Platforms[i]
	}

	c.tokenSet = make(map[string]struct{}, len(c.Server.Tokens))
	for _, t := range c.Server.Tokens {
		c.tokenSet[t] = struct{}{}
	}

	c.titleMatchRules = make(map[string]*TitleMatchRule, len(c.Tokenizer.TitleMatchList))
	for i := range c.Tokenizer.TitleMatchList {
		r := &c.Tokenizer.TitleMatchList[i]
		c.titleMatchRules[r.Title+"\x00"+r.Platform] = r
	}

	c.yearMatchRules = make(map[string][]*YearMatchRule, len(c.Tokenizer.YearMatchList))
	for i := range c.Tokenizer.YearMatchList {
		y := &c.Tokenizer.YearMatchList[i]
		c.yearMatchRules[y.Title] = append(c.yearMatchRules[y.Title], y)
	}
}

func readConfigFile(path string) ([]byte, string, error) {
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", fmt.Errorf("read config %s: %w", path, err)
		}
		return data, path, nil
	}

	if p := os.Getenv(configPathEnv); p != "" {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, "", fmt.Errorf("read config from %s (%s): %w", configPathEnv, p, err)
		}
		return data, p, nil
	}

	var candidates []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".config", "danmaku-tool", "config.yaml"))
	}
	if execPath, err := os.Executable(); err == nil && execPath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(execPath), "config.yaml"))
	}

	for _, candidate := range candidates {
		data, err := os.ReadFile(candidate)
		if err == nil {
			return data, candidate, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, "", fmt.Errorf("read config %s: %w", candidate, err)
		}
	}

	return nil, "", errors.New("danmaku config file not found")
}

// GetPlatformConfig returns the platform configuration by name in O(1).
func (c *DanmakuConfig) GetPlatformConfig(platform string) *PlatformConfig {
	if c == nil {
		return nil
	}
	return c.platformMap[platform]
}

// ValidToken checks whether token is authorized in O(1).
func (c *DanmakuConfig) ValidToken(token string) bool {
	if c == nil {
		return false
	}
	_, ok := c.tokenSet[token]
	return ok
}

// MatchTitleRule finds a title replacement rule by title and platform in O(1).
func (c *DanmakuConfig) MatchTitleRule(title, platform string) *TitleMatchRule {
	if c == nil {
		return nil
	}
	return c.titleMatchRules[title+"\x00"+platform]
}

// MatchYearRule finds the first matching year override rule by title and seasonID.
func (c *DanmakuConfig) MatchYearRule(title string, seasonID int) *YearMatchRule {
	if c == nil {
		return nil
	}
	for _, y := range c.yearMatchRules[title] {
		if y.Season == nil || *y.Season < 0 || seasonID == *y.Season {
			return y
		}
	}
	return nil
}

type DanmakuConfig struct {
	ConfPath  string           `yaml:"-"`
	Timezone  string           `yaml:"timezone"`
	Debug     bool             `yaml:"debug"`
	SavePath  string           `yaml:"save-path"`
	DanDan    DandanConfig     `yaml:"dandan"`
	UA        string           `yaml:"ua"`
	Platforms []PlatformConfig `yaml:"platforms"`
	Emby      EmbyConfig       `yaml:"emby"`
	Server    ServerConfig     `yaml:"server"`
	Tokenizer TokenizerConfig  `yaml:"tokenizer"`

	platformMap     map[string]*PlatformConfig
	tokenSet        map[string]struct{}
	titleMatchRules map[string]*TitleMatchRule
	yearMatchRules  map[string][]*YearMatchRule
}

type DandanConfig struct {
	CacheTimeout int    `yaml:"cache-timeout"`
	Mode         string `yaml:"mode"`
	Timeout      int    `yaml:"timeout"`
	DisableAuth  bool   `yaml:"disable-auth"` // 是否禁用API验证
}

type TokenizerConfig struct {
	TitleMatchList []TitleMatchRule `yaml:"title-match-list"`
	YearMatchList  []YearMatchRule  `yaml:"year-match-list"`
	Rematch        []Rematch        `yaml:"rematch"`
}

type YearMatchRule struct {
	Title  string `yaml:"title"`
	Season *int   `yaml:"season"`
	Year   int    `yaml:"year"`
}

type TitleMatchRule struct {
	Title       string `yaml:"title"`
	Replacement string `yaml:"replacement"`
	Platform    string `yaml:"platform"`
	Mode        string `yaml:"mode"`
}

type Rematch struct {
	Platform string `yaml:"platform"`
	MediaID  string `yaml:"media-id"`
	Targets  []struct {
		Item   string `yaml:"item"`
		Union  bool   `yaml:"union"`
		Source string `yaml:"source"`
	} `yaml:"targets"`
	Episodes []struct {
		Season  int    `yaml:"season"`
		Episode string `yaml:"episode"`
	} `yaml:"episodes"`
}

func (t TokenizerConfig) MediaRematch(platform, mediaID string, seasonID int) bool {
	if platform == "" || mediaID == "" {
		return false
	}
	for _, re := range t.Rematch {
		if len(re.Targets) > 0 && mediaID == re.MediaID {
			return true
		}
		if re.Platform == platform && mediaID == re.MediaID {
			for _, ep := range re.Episodes {
				if ep.Season == seasonID {
					return true
				}
			}
		}
	}
	return false
}

type EmbyConfig struct {
	URL   string `yaml:"url"`
	User  string `yaml:"user"`
	Token string `yaml:"token"`
}

type ServerConfig struct {
	Port    int      `yaml:"port"`    // can be overwritten by cli parameter
	Timeout int      `yaml:"timeout"` // 全局api超时时间
	Tokens  []string `yaml:"tokens"`  // token配置
}

type PlatformConfig struct {
	Name                string   `yaml:"name"`
	Priority            int      `yaml:"priority"`
	Cookie              string   `yaml:"cookie"`
	MaxWorker           int      `yaml:"max-worker"`
	Timeout             int64    `yaml:"timeout"` // in seconds
	MergeDanmakuInMills int64    `yaml:"merge-danmaku-in-mills"`
	Persists            []string `yaml:"persists"`
	PersistExpire       int      `yaml:"persist-expire"`
}

func (p PlatformConfig) Disabled() bool {
	return p.Priority < 0
}

func (p PlatformConfig) FileExpire(end time.Time) bool {
	if p.PersistExpire <= 0 {
		return false
	}
	return int(time.Since(end).Seconds()) > p.PersistExpire
}
