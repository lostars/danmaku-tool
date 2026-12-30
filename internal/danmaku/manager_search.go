package danmaku

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/utils"
)

const searchMediaC = "search_media"

func (m *Manager) MatchMedia(ctx context.Context, param MatchParam) []*Media {
	start := time.Now()
	// 如果未设置季信息，则从标题中解析
	if param.SeasonID < 0 {
		param.SeasonID = MatchSeason(param.Title)
	}
	// 如果是搜索模式则默认不匹配年份
	matchYear := param.Mode != Search
	if y := m.cfg.MatchYearRule(param.Title, param.SeasonID); y != nil {
		// 如果手动设置了年份匹配 则跳过从元数据获取年份
		utils.InfoLog(searchMediaC, "matched year-match-list", "title", param.Title, "year", y.Year, "season", y.Season)
		matchYear = false
		param.ProductionYear = y.Year
	}
	// 预处理标题
	param.Title = ClearTitleAndSeason(param.Title)
	// 从元数据提供商获取年份信息
	if matchYear {
		seasonStr := strconv.FormatInt(int64(param.SeasonID), 10)
		for _, meta := range m.MetadataServices() {
			year, err := meta.Year(ctx, param.Title, seasonStr)
			if err != nil {
				utils.ErrorLog(searchMediaC, err.Error())
			}
			if year > 0 {
				param.ProductionYear = year
				utils.InfoLog(searchMediaC, "matched year", "title", param.Title, "year", year, "source", meta.Source())
				// 匹配到一个即可
				break
			}
		}
	}
	preprocessCost := time.Since(start).Milliseconds()

	start = time.Now()
	scrapers := m.Scrapers()
	ch := make(chan []*Media, len(scrapers))
	var wg sync.WaitGroup
	wg.Add(len(scrapers))
	for _, s := range scrapers {
		go func(scraper Scraper) {
			defer wg.Done()
			// 并发 复制参数进行处理
			searchParam := param
			searchParam.CheckEm = scraper.CheckEm()
			searchParam.Platform = scraper.Platform()

			matchStart := time.Now()
			media, err := scraper.Match(ctx, searchParam)
			if err != nil {
				utils.ErrorLog(searchMediaC, err.Error(), "platform", scraper.Platform(), "title", param.Title)
				return
			}
			utils.InfoLog(searchMediaC, "match done", "platform", scraper.Platform(), "cost_ms", time.Since(matchStart).Milliseconds())
			if len(media) < 1 {
				utils.DebugLog(searchMediaC, "match no result", "platform", scraper.Platform())
			}
			ch <- media
		}(s)
	}
	go func() {
		wg.Wait()
		close(ch)
	}()

	result := make([]*Media, 0, 32)
	for batch := range ch {
		for _, media := range batch {
			// 过滤掉没有ep的剧集
			if len(media.Episodes) < 1 && media.EpisodeCount <= 0 {
				continue
			}
			// 剧集匹配规则
			if param.SeasonID >= 0 {
				m.rematch(ctx, media, param)
			}
			result = append(result, media)
		}
	}
	matchCost := time.Since(start).Milliseconds()

	// 结果稳定排序，按平台优先级升序
	slices.SortStableFunc(result, func(a, b *Media) int {
		pa, pb := math.MaxInt, math.MaxInt
		if cfgA := m.cfg.GetPlatformConfig(string(a.Platform)); cfgA != nil {
			pa = cfgA.Priority
		}
		if cfgB := m.cfg.GetPlatformConfig(string(b.Platform)); cfgB != nil {
			pb = cfgB.Priority
		}
		return cmp.Compare(pa, pb)
	})

	utils.DebugLog(searchMediaC, "media match finished",
		"cost_ms", matchCost+preprocessCost,
		"match_ms", matchCost,
		"preprocess_ms", preprocessCost)

	return result
}

func (m *Manager) rematch(ctx context.Context, media *Media, param MatchParam) {
	if m.cfg == nil {
		return
	}
	for _, re := range m.cfg.Tokenizer.Rematch {
		if re.Platform != string(media.Platform) {
			continue
		}
		if re.MediaID != media.ID {
			scraper := m.GetScraper(string(media.Platform))
			// 支持iqiyi字符串id配置
			if parser, ok := scraper.(MediaIDParser); ok {
				number := parser.ParseNumber(re.MediaID)
				if number <= 0 || media.ID != strconv.FormatInt(number, 10) {
					continue
				}
			} else {
				continue
			}
		}
		if len(re.Targets) > 0 {
			m.targetMatch(ctx, media, re, param)
			return
		}

		for _, epMatch := range re.Episodes {
			if epMatch.Season != param.SeasonID {
				continue
			}
			matches := strings.Split(epMatch.Episode, ",")
			if len(matches) < 1 {
				return
			}

			eps := make([]*MediaEpisode, 0, len(media.Episodes))
			index := int64(1)
			for _, match := range matches {
				start, end, ok := rangeMatch(match)
				for i, ep := range media.Episodes {
					epID, err := strconv.ParseInt(ep.EpisodeID, 10, 64)
					if err != nil {
						epID = int64(i + 1)
					}
					if ok {
						if epID >= start && epID <= end {
							eps = append(eps, &MediaEpisode{
								ID:        ep.ID,
								EpisodeID: strconv.FormatInt(index, 10),
								Title:     ep.Title,
							})
							index++
						}
					} else if strconv.FormatInt(epID, 10) == match {
						eps = append(eps, &MediaEpisode{
							ID:        ep.ID,
							EpisodeID: strconv.FormatInt(index, 10),
							Title:     ep.Title,
						})
						index++
						break
					}
				}
			}
			media.Episodes = eps
			// 匹配到搜索的季即可
			return
		}
	}
}

func (m *Manager) targetMatch(ctx context.Context, media *Media, re config.Rematch, param MatchParam) {
	itemData := make([]map[int]int64, 0, len(re.Targets))
	target := -1
	union := false
	for i, item := range re.Targets {
		metadata := m.GetMetadata(item.Source)
		if metadata == nil {
			utils.ErrorLog(searchMediaC, "metadata source not found", "source", item.Source)
			continue
		}
		if eps, err := metadata.Episodes(ctx, item.Item); err == nil && len(eps) > 0 {
			itemMap := make(map[int]int64)
			for _, s := range eps {
				if target < 0 && ClearTitleAndSeason(s.Title) == param.Title {
					target = i
					union = item.Union
				}
				itemMap[s.SeasonID]++
			}
			itemData = append(itemData, itemMap)
		}
	}
	if target < 0 {
		return
	}

	var start, end int64
	preCount := int64(0)
outer:
	for i, d := range itemData {
		maxSeason := 0
		for k := range d {
			if k > maxSeason {
				maxSeason = k
			}
		}
		seasons := make([]int64, maxSeason+1)
		for k, v := range d {
			if k >= 0 {
				seasons[k] = v
			}
		}
		if i == target {
			for s, v := range seasons {
				if param.SeasonID == s {
					end = start + v
					start++
					break outer
				}
				start += v
				preCount += v
			}
		} else {
			for _, v := range seasons {
				start += v
			}
		}
	}
	if end <= 0 {
		return
	}
	eps := make([]*MediaEpisode, 0, max(end-start+1, 0))
	index := preCount + 1
	preIndex := int64(0)
	for _, ep := range media.Episodes {
		epID, err := strconv.ParseInt(ep.EpisodeID, 10, 64)
		if err != nil {
			return
		}
		if epID >= start && epID <= end {
			id := epID
			if union {
				// 处理漏集
				if preIndex > 0 && epID-preIndex > 1 {
					id = index + epID - preIndex
				} else {
					id = index
				}
				index++
				preIndex = epID
			}
			eps = append(eps, &MediaEpisode{
				ID:        ep.ID,
				EpisodeID: strconv.FormatInt(id, 10),
				Title:     ep.Title,
			})
		}
	}
	utils.DebugLog(searchMediaC, "targets match",
		"title", media.Title,
		"id", media.ID,
		"start", start,
		"end", end,
		"index", index,
		"target", target)
	media.Episodes = eps
}

func rangeMatch(match string) (int64, int64, bool) {
	left, right, ok := strings.Cut(match, "-")
	if !ok || strings.ContainsRune(right, '-') {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(left, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	end, err := strconv.ParseInt(right, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return start, end, true
}
