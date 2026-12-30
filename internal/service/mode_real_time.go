package service

import (
	"compress/gzip"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
	"danmaku-tool/internal/web"
)

/*
	dandan api 实时模式，将dandan api的 episodeId 通过规则映射在内存中
	episodeId -> memory_cache -> [platform]\x00[id]\x00[id] -> platform scraper

	最终用于获取弹幕的都是各平台视频id字符串，方便后续服务以无状态运行。
	映射关系通过gob写入文件并gzip压缩进行持久化

	memory_cache 指的是 episodeId 和 实际剧集信息的映射关系，并不是指缓存弹幕数据或者剧集信息本身。
*/

const (
	localCacheFile   = "data.gob.gz"
	realTimeServiceC = "real_time_service"
	keySeparator     = "\x00"
)

// idStoreSnapshot defines the exact gob wire schema for data.gob.gz backward compatibility.
type idStoreSnapshot struct {
	ForwardMap  map[string]int64
	ReverseMap  map[int64]string
	IdAllocator int64 //nolint:staticcheck // ST1003: field name must remain IdAllocator for gob backward compatibility with existing data.gob.gz
}

type RealTimeService struct {
	cfg       *config.DanmakuConfig
	manager   *danmaku.Manager
	converter *Converter
	dataPath  string

	lock        sync.RWMutex
	forwardMap  map[string]int64
	reverseMap  map[int64]string
	idAllocator int64
}

func NewRealTimeService(cfg *config.DanmakuConfig, manager *danmaku.Manager, conv *Converter) (*RealTimeService, error) {
	dataPath := localCacheFile
	if cfg != nil && cfg.ConfPath != "" {
		dataPath = filepath.Join(filepath.Dir(cfg.ConfPath), localCacheFile)
	}
	s := &RealTimeService{
		cfg:         cfg,
		manager:     manager,
		converter:   conv,
		dataPath:    dataPath,
		forwardMap:  make(map[string]int64, 1000),
		reverseMap:  make(map[int64]string, 1000),
		idAllocator: 1,
	}
	if err := s.Load(); err != nil {
		return nil, err
	}
	utils.InfoLog(realTimeServiceC, "mode enabled", "mode", s.Mode())
	return s, nil
}

// Close atomically persists the ID mapping cache to disk.
func (c *RealTimeService) Close() error {
	return c.Save()
}

// Save atomically encodes and gzips the ID mapping snapshot to dataPath.
func (c *RealTimeService) Save() (retErr error) {
	c.lock.RLock()
	defer c.lock.RUnlock()

	dir := filepath.Dir(c.dataPath)
	tmp, err := os.CreateTemp(dir, ".data.gob.gz.*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temp data file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		if retErr != nil {
			_ = os.Remove(tmpName)
		}
	}()

	gz := gzip.NewWriter(tmp)
	snapshot := idStoreSnapshot{
		ForwardMap:  c.forwardMap,
		ReverseMap:  c.reverseMap,
		IdAllocator: c.idAllocator,
	}
	if err := gob.NewEncoder(gz).Encode(&snapshot); err != nil {
		_ = gz.Close()
		_ = tmp.Close()
		return fmt.Errorf("failed to encode data: %w", err)
	}
	if err := gz.Close(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to finalize gzip data: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temp data file: %w", err)
	}
	if err := os.Rename(tmpName, c.dataPath); err != nil {
		return fmt.Errorf("failed to replace data file: %w", err)
	}

	utils.InfoLog(realTimeServiceC, "save mapping cache to file success")
	return nil
}

func (c *RealTimeService) Load() error {
	c.lock.Lock()
	defer c.lock.Unlock()

	file, err := os.Open(c.dataPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		c.forwardMap = make(map[string]int64, 1000)
		c.reverseMap = make(map[int64]string, 1000)
		c.idAllocator = 1
		return nil
	}
	defer utils.SafeClose(file)

	gz, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("failed to decode data: %w", err)
	}
	defer utils.SafeClose(gz)

	var snapshot idStoreSnapshot
	if err := gob.NewDecoder(gz).Decode(&snapshot); err != nil {
		return fmt.Errorf("failed to decode data: %w", err)
	}
	if snapshot.ForwardMap == nil {
		snapshot.ForwardMap = make(map[string]int64, 1000)
	}
	if snapshot.ReverseMap == nil {
		snapshot.ReverseMap = make(map[int64]string, 1000)
	}
	if snapshot.IdAllocator < 1 {
		snapshot.IdAllocator = 1
	}

	c.forwardMap = snapshot.ForwardMap
	c.reverseMap = snapshot.ReverseMap
	c.idAllocator = snapshot.IdAllocator

	var size int64
	if fileInfo, err := file.Stat(); err == nil {
		size = fileInfo.Size()
	}
	utils.InfoLog(realTimeServiceC, "mapping cache loaded", "next_id", c.idAllocator, "file_size_bytes", size)
	return nil
}

func (c *RealTimeService) Match(ctx context.Context, param MatchParam) (*DanDanResult, error) {
	matches := danmaku.SeriesRegex.FindStringSubmatch(param.FileName)
	epID := int64(-1)
	searchMovies := true
	// 兼容搜索标题为 "xxxx S01E01" 格式
	// 如果无法匹配则默认匹配电影
	searchParam := danmaku.MatchParam{
		DurationSeconds: param.DurationSeconds,
		SeasonID:        -1,
		// match接口用等于判断，防止匹配出错误弹幕
		Mode:  danmaku.Equals,
		Title: param.FileName,
	}
	if len(matches) > 3 {
		ssID, _ := strconv.ParseInt(matches[2], 10, 64)
		epID, _ = strconv.ParseInt(matches[3], 10, 64)
		searchParam.Title = matches[1]
		searchParam.SeasonID = int(ssID)
		searchParam.EpisodeID = int(epID)
		searchMovies = false
	}

	result := &DanDanResult{
		Matches: make([]Match, 0, 10),
		Success: true,
	}

	media := c.manager.MatchMedia(ctx, searchParam)
	epStr := strconv.FormatInt(epID, 10)
	// 客户端只会使用第一个结果 但依旧匹配所有搜索结果用于接口调试
	for _, m := range media {
		m.DandanType()
		match := Match{
			AnimeTitle: fmt.Sprintf("%s [%s]", m.Title, string(m.Platform)),
			AnimeID:    int(c.getGlobalID(string(m.Platform), m.ID, "")),
			Type:       string(m.Type),
			TypeDesc:   m.TypeDesc,
		}
		if searchMovies {
			if len(m.Episodes) == 0 {
				continue
			}
			result.IsMatched = true
			match.EpisodeID = c.getGlobalID(string(m.Platform), m.ID, m.Episodes[0].ID)
			match.EpisodeTitle = m.Episodes[0].Title
			result.Matches = append(result.Matches, match)
			utils.InfoLog(realTimeServiceC, "movie matched", "platform", m.Platform, "title", param.FileName)
		} else {
			for _, ep := range m.Episodes {
				if ep.EpisodeID != epStr {
					continue
				}
				utils.InfoLog(realTimeServiceC, "ep matched", "platform", m.Platform, "title", param.FileName, "ep", ep.EpisodeID)
				result.IsMatched = true
				match.EpisodeID = c.getGlobalID(string(m.Platform), m.ID, ep.ID)
				match.EpisodeTitle = ep.Title
				result.Matches = append(result.Matches, match)
			}
		}
	}

	return result, nil
}

func (c *RealTimeService) GetDanmaku(ctx context.Context, param CommentParam) (*CommentResult, error) {
	platform, _, epID, found := c.decodeGlobalID(param.ID)
	utils.DebugLog(realTimeServiceC, "decode id result", "found", found, "platform", platform, "epId", epID)
	if !found || epID == "" {
		return &CommentResult{}, nil
	}
	scraper := c.manager.GetScraper(platform)
	if scraper == nil {
		return nil, fmt.Errorf("unknown platform %s", platform)
	}
	data, err := scraper.GetDanmaku(ctx, epID)
	if err != nil {
		utils.ErrorLog(realTimeServiceC, err.Error())
		return nil, err
	}

	// merge danmaku
	if platformConfig := c.cfg.GetPlatformConfig(string(scraper.Platform())); platformConfig != nil {
		data = danmaku.MergeDanmaku(data, platformConfig.MergeDanmakuInMills, 0)
	}

	return buildCommentResult(data, c.converter, param.Convert), nil
}

func (c *RealTimeService) Mode() Mode {
	return ModeRealTime
}

func combineKey(platform, ssID, epID string) string {
	return platform + keySeparator + ssID + keySeparator + epID
}

func (c *RealTimeService) getGlobalID(platform, ssID, epID string) int64 {
	key := combineKey(platform, ssID, epID)

	// 使用读锁快速检查是否已存在
	c.lock.RLock()
	if id, ok := c.forwardMap[key]; ok {
		c.lock.RUnlock()
		return id
	}
	c.lock.RUnlock()

	c.lock.Lock()
	defer c.lock.Unlock()

	if id, ok := c.forwardMap[key]; ok {
		return id
	}

	newID := c.idAllocator
	c.idAllocator++

	c.forwardMap[key] = newID
	c.reverseMap[newID] = key

	return newID
}

func (c *RealTimeService) decodeGlobalID(globalID int64) (platform, ssID, epID string, found bool) {
	c.lock.RLock()
	key, ok := c.reverseMap[globalID]
	c.lock.RUnlock()
	if !ok {
		return "", "", "", false
	}
	p0, rest, ok := strings.Cut(key, keySeparator)
	if !ok {
		return "", "", "", false
	}
	p1, p2, ok := strings.Cut(rest, keySeparator)
	if !ok || strings.Contains(p2, keySeparator) {
		return "", "", "", false
	}
	return p0, p1, p2, true
}

func (c *RealTimeService) SearchAnime(ctx context.Context, title string) *DanDanAnimeResult {
	param := danmaku.MatchParam{
		Title:    title,
		Mode:     danmaku.Search,
		SeasonID: -1,
	}

	media := c.manager.MatchMedia(ctx, param)
	anime := make([]AnimeResult, 0, len(media))
	for _, m := range media {
		m.DandanType()
		id := c.getGlobalID(string(m.Platform), m.ID, "")
		anime = append(anime, AnimeResult{
			AnimeID:      id,
			BangumiID:    strconv.FormatInt(id, 10),
			AnimeTitle:   fmt.Sprintf("%s [%s]", m.Title, m.Platform),
			Type:         string(m.Type),
			TypeDesc:     m.TypeDesc,
			ImageURL:     m.Cover,
			EpisodeCount: m.EpisodeCount,
			// 该字段必须返回，否则 Yamby 闪退
			StartDate: m.FormatPubTime(true),
		})
	}

	return &DanDanAnimeResult{
		Success: true,
		Anime:   anime,
	}
}

func (c *RealTimeService) AnimeInfo(ctx context.Context, id string) (*DanDanAnimeInfoResult, error) {
	globalID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil, web.ErrBadRequestOf("invalid id")
	}
	platform, ssID, _, found := c.decodeGlobalID(globalID)
	if !found {
		return nil, web.ErrBadRequestOf("invalid id")
	}
	scraper := c.manager.GetScraper(platform)
	if scraper == nil {
		return nil, fmt.Errorf("unknown platform %s", platform)
	}
	media, err := scraper.Media(ctx, ssID)
	if err != nil {
		utils.ErrorLog(realTimeServiceC, err.Error())
		return nil, err
	}
	media.DandanType()

	animeID := c.getGlobalID(string(media.Platform), media.ID, "")
	animeIDStr := strconv.FormatInt(animeID, 10)
	eps := make([]EpisodeResult, 0, len(media.Episodes))
	for _, ep := range media.Episodes {
		eps = append(eps, EpisodeResult{
			SeasonID:      animeIDStr,
			EpisodeID:     c.getGlobalID(string(media.Platform), media.ID, ep.ID),
			EpisodeTitle:  ep.Title,
			EpisodeNumber: ep.EpisodeID,
		})
	}

	anime := &AnimeResult{
		AnimeID:      animeID,
		BangumiID:    animeIDStr,
		AnimeTitle:   media.Title,
		Type:         string(media.Type),
		TypeDesc:     media.TypeDesc,
		ImageURL:     media.Cover,
		EpisodeCount: len(media.Episodes),
		Episodes:     eps,
		StartDate:    media.FormatPubTime(false),
	}

	return &DanDanAnimeInfoResult{
		Success: true,
		Bangumi: anime,
	}, nil
}
