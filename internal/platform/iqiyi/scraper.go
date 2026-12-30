package iqiyi

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

func (c *Client) Match(ctx context.Context, param danmaku.MatchParam) ([]*danmaku.Media, error) {
	keyword := param.Title
	const api = "https://mesh.if.iqiyi.com/portal/lw/search/homePageV3?"
	params := url.Values{
		"key":      {keyword},
		"pageNum":  {"1"},
		"pageSize": {"25"},
		"mode":     {"1"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Origin", "https://www.iqiyi.com")
	req.Header.Set("Referer", "https://www.iqiyi.com")
	resp, err := c.DoReq(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	var result SearchResult
	if err := utils.DecodeOKResp(resp, &result); err != nil {
		return nil, err
	}
	if !result.success() {
		return nil, fmt.Errorf("search error: %d", result.Code)
	}
	if len(result.Data.Templates) == 0 {
		return nil, fmt.Errorf("search empty templates: %s", keyword)
	}

	cfg := c.manager.Config()
	media := make([]*danmaku.Media, 0, len(result.Data.Templates))
	for _, t := range result.Data.Templates {
		if t.Template == 112 {
			// 112 内容聚合页面 单独处理
			for _, intent := range t.IntentAlbumInfos {
				// 聚合页面暂时不处理 siteId
				// t.S3 = "专辑列表竖图" 不会返回 siteId

				// 匹配albumId
				albumMatches := albumRegex.FindStringSubmatch(intent.PlayURL)
				var mediaID string
				epCount := int64(0)
				if len(albumMatches) >= 2 {
					mediaID = albumMatches[1]
					epNumbers := epNumberRegex.FindStringSubmatch(intent.SubscriptContent)
					if len(epNumbers) > 2 {
						epCount, _ = strconv.ParseInt(epNumbers[1], 10, 64)
					} else {
						utils.ErrorLog(string(danmaku.Iqiyi), "not match ep count number", "subscript", intent.SubscriptContent)
					}
				} else {
					// 默认电影为一集
					epCount = 1
					// 如果匹配不到则是电影一类，匹配tvId
					playURLMatches := tvIDRegex.FindStringSubmatch(intent.PlayURL)
					if len(playURLMatches) < 2 {
						continue
					}
					mediaID = base64.StdEncoding.EncodeToString([]byte(playURLMatches[1]))
				}
				year, _ := strconv.ParseInt(intent.Superscript, 10, 64)
				matchParam := danmaku.InternalMatchParam{
					Title:   intent.Title,
					Year:    int(year),
					MediaID: mediaID,
				}
				match := param.Match(cfg, matchParam)
				if utils.DebugEnabled() {
					utils.DebugLog(string(danmaku.Iqiyi), fmt.Sprintf("[%s] match [%s]: %v", intent.Title, param.Title, match))
				}
				if !match {
					continue
				}
				if param.Mode == danmaku.Search {
					m := &danmaku.Media{
						ID:           mediaID,
						InternalType: intent.Channel,
						Platform:     danmaku.Iqiyi,
						Title:        intent.Title,
						Cover:        intent.Img,
						Year:         int(year),
						Desc:         intent.PromptDesc,
						EpisodeCount: int(epCount),
					}
					m.MediaType(c)
					media = append(media, m)
				} else {
					if m, err := c.Media(ctx, mediaID); err == nil {
						m.Year = int(year)
						m.EpisodeCount = len(m.Episodes)
						media = append(media, m)
					} else {
						utils.ErrorLog(string(danmaku.Iqiyi), err.Error())
					}
				}
			}
			continue
		}
		// 过滤非iqiyi平台数据
		if t.AlbumInfo.SiteID != "iqiyi" || !t.validTemplate() {
			continue
		}
		albumMatches := albumRegex.FindStringSubmatch(t.AlbumInfo.PlayURL)
		mediaID := ""
		if len(albumMatches) >= 2 {
			mediaID = albumMatches[1]
		}
		// Subtitle 是年份
		year, _ := strconv.ParseInt(t.AlbumInfo.Subtitle, 10, 64)
		matchParam := danmaku.InternalMatchParam{
			Title:   t.AlbumInfo.Title,
			Year:    int(year),
			MediaID: mediaID,
		}
		match := param.Match(cfg, matchParam)
		if utils.DebugEnabled() {
			utils.DebugLog(string(danmaku.Iqiyi), fmt.Sprintf("[%s] match [%s]: %v", t.AlbumInfo.Title, param.Title, match))
		}
		if !match {
			continue
		}

		var eps []*danmaku.MediaEpisode
		if t.AlbumInfo.Videos != nil {
			// 剧集
			if len(t.AlbumInfo.Videos) == 0 || len(albumMatches) < 2 {
				continue
			}
			eps = make([]*danmaku.MediaEpisode, 0, len(t.AlbumInfo.Videos))
			mediaID = albumMatches[1]
			for _, v := range t.AlbumInfo.Videos {
				epMatches := tvIDRegex.FindStringSubmatch(v.PlayURL)
				if len(epMatches) < 2 || danmaku.InvalidEpTitle(v.Subtitle) {
					continue
				}
				// 如果不是数字类型，则可能是花絮一类
				if _, e := strconv.ParseInt(v.Number, 10, 64); e != nil {
					continue
				}
				eps = append(eps, &danmaku.MediaEpisode{
					ID:        epMatches[1],
					EpisodeID: v.Number,
					Title:     v.Subtitle,
				})
			}
		} else {
			// 匹配到tvId
			playURLMatches := tvIDRegex.FindStringSubmatch(t.AlbumInfo.PlayURL)
			if len(playURLMatches) < 2 {
				continue
			}
			// 电影没有albumId 使用的是base64(tvId) 方便在获取详情时区分是albumId还是tvId
			mediaID = base64.StdEncoding.EncodeToString([]byte(playURLMatches[1]))
			eps = []*danmaku.MediaEpisode{
				{
					ID:        playURLMatches[1],
					EpisodeID: t.AlbumInfo.Title,
					Title:     t.AlbumInfo.Title,
				},
			}
		}

		m := &danmaku.Media{
			ID:           mediaID,
			InternalType: t.AlbumInfo.Channel,
			Platform:     danmaku.Iqiyi,
			Title:        t.AlbumInfo.Title,
			Cover:        t.AlbumInfo.Img,
			Year:         int(year),
			Desc:         t.AlbumInfo.Introduction,
			Episodes:     eps,
			EpisodeCount: len(eps),
		}
		m.MediaType(c)
		media = append(media, m)
	}

	return media, nil
}

func (c *Client) GetDanmaku(ctx context.Context, id string) ([]*danmaku.StandardDanmaku, error) {
	tvID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil, err
	}
	baseInfo, err := c.videoBaseInfo(ctx, tvID)
	if err != nil {
		return nil, err
	}
	return c.scrapeDanmaku(ctx, baseInfo, tvID), nil
}

func (c *Client) Scrape(ctx context.Context, idStr string) error {
	// https://www.iqiyi.com/a_15qrt88gex9.html albumId: 15qrt88gex9
	showID := c.ParseNumber(idStr)
	if showID > 0 {
		media, err := c.Media(ctx, strconv.FormatInt(showID, 10))
		if err == nil {
			if len(media.Episodes) < 1 {
				return errors.New("get album failed, invalid album id")
			}
			for _, ep := range media.Episodes {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err := c.scrapeByID(ctx, ep.ID); err != nil {
					utils.ErrorLog(string(danmaku.Iqiyi), "scrape failed", "epId", ep.ID, "error", err)
				}
			}
			return nil
		}
	}

	return c.scrapeByID(ctx, idStr)
}

func (c *Client) scrapeByID(ctx context.Context, idStr string) error {
	// 支持数字tvId
	tvID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		tvID = c.ParseNumber(idStr)
		if tvID <= 0 {
			return fmt.Errorf("invalid id: %s", idStr)
		}
	}
	utils.DebugLog(string(danmaku.Iqiyi), "parsed tvid", "id", idStr, "tvId", tvID)
	baseInfo, err := c.videoBaseInfo(ctx, tvID)
	if err != nil {
		return err
	}

	albumIDStr := strconv.FormatInt(baseInfo.Data.AlbumID, 10)
	tvIDStr := strconv.FormatInt(baseInfo.Data.TVID, 10)
	saveDir := filepath.Join(c.manager.Config().SavePath, string(danmaku.Iqiyi), albumIDStr)
	serializer := &danmaku.SerializerData{
		EpisodeID:       tvIDStr,
		SeasonID:        albumIDStr,
		DurationInMills: int64(baseInfo.Data.DurationSec) * 1000,
		Platform:        danmaku.Iqiyi,
		FullPath:        saveDir,
		Filename:        tvIDStr,
	}
	if err := c.manager.CheckFile(serializer); err != nil {
		return err
	}

	serializer.Data = c.scrapeDanmaku(ctx, baseInfo, tvID)

	c.manager.WriteFile(serializer)

	return nil
}
