package youku

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

func (c *Client) Scrape(ctx context.Context, id string) error {
	// check showId first
	media, err := c.Media(ctx, id)
	if err == nil {
		if len(media.Episodes) == 0 {
			return errors.New("get ep failed, invalid showId")
		}
		for _, ep := range media.Episodes {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := c.scrapeByID(ctx, ep.ID); err != nil {
				utils.ErrorLog(string(danmaku.Youku), "scrape failed", "epId", ep.ID, "error", err)
			}
		}

		return nil
	}

	return c.scrapeByID(ctx, id)
}

func (c *Client) scrapeByID(ctx context.Context, vid string) error {
	info, _, err := c.videoInfo(ctx, vid)
	if err != nil {
		return err
	}

	durationInSeconds, err := strconv.ParseFloat(info.Seconds, 64)
	if err != nil {
		return err
	}

	saveDir := filepath.Join(c.manager.Config().SavePath, string(danmaku.Youku), info.ShowID)
	serializer := &danmaku.SerializerData{
		EpisodeID:       vid,
		SeasonID:        info.ShowID,
		DurationInMills: int64(durationInSeconds * 1000),
		Platform:        danmaku.Youku,
		FullPath:        saveDir,
		Filename:        vid,
	}
	if err := c.manager.CheckFile(serializer); err != nil {
		return err
	}

	// 1分钟分片
	segmentsLen := int(durationInSeconds/60 + 1)

	serializer.Data = c.scrapeDanmaku(ctx, vid, segmentsLen)

	c.manager.WriteFile(serializer)

	return nil
}

func (c *Client) Match(ctx context.Context, param danmaku.MatchParam) ([]*danmaku.Media, error) {
	keyword := param.Title

	params := map[string]any{
		"searchType": 1,
		"keyword":    keyword,
		"pg":         1,
		"pz":         30,
		"appCaller":  "pc",
		"appScene":   "mobile_multi",
		// 只搜索 影视 分类
		"categories": "2007",
		// 重要 不同版本返回了不同字段 注意和调试时候保持一致
		"sdkver":       313,
		"pcKuFlixMode": 1,
	}

	urlParams, _, tk, err := c.sign(params, search)
	if err != nil {
		return nil, err
	}
	paramsBytes, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	urlParams.Set("data", string(paramsBytes))

	api := fmt.Sprintf("https://acs.youku.com/h5/%s/2.0/?%s", search.api, urlParams.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return nil, err
	}
	c.setReq(req, tk)

	resp, err := c.DoReq(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	var apiResult APIResult
	if err := utils.DecodeOKResp(resp, &apiResult); err != nil {
		return nil, err
	}
	if !apiResult.success() {
		return nil, fmt.Errorf("match request fail: %s", strings.Join(apiResult.Ret, ","))
	}
	if len(apiResult.Data.Nodes) < 1 {
		return nil, fmt.Errorf("empty nodes: %s", keyword)
	}

	cfg := c.manager.Config()
	result := make([]*danmaku.Media, 0, len(apiResult.Data.Nodes))
	for _, n := range apiResult.Data.Nodes {
		if len(n.Nodes) == 0 || len(n.Nodes[0].Nodes) < 1 {
			continue
		}
		mediaInfo := n.Nodes[0].Nodes[0].Data
		if mediaInfo.HasYouku != 1 || mediaInfo.IsYouku != 1 || mediaInfo.IsTrailer == 1 {
			continue
		}
		// 过滤标签
		if blacklistRegex.MatchString(mediaInfo.PosterDTO.IconCorner.TagText) {
			continue
		}
		// 过滤黑名单分类
		if blacklistCatsRegex.MatchString(mediaInfo.Cats) {
			continue
		}
		// 过滤年份
		yearMatches := yearMatchRegex.FindStringSubmatch(mediaInfo.FeatureDTO.Text)
		if len(yearMatches) < 2 {
			continue
		}
		year, _ := strconv.ParseInt(yearMatches[1], 10, 64)
		matchParam := danmaku.InternalMatchParam{
			Title:   mediaInfo.TempTitle,
			Year:    int(year),
			MediaID: mediaInfo.RealShowID,
		}
		match := param.Match(cfg, matchParam)
		if utils.DebugEnabled() {
			utils.DebugLog(string(danmaku.Youku), fmt.Sprintf("[%s] match [%s]: %v", mediaInfo.TempTitle, param.Title, match))
		}
		if !match {
			continue
		}
		// 再次过滤优酷特有的垃圾标题
		if blacklistTitleRegex.MatchString(mediaInfo.TempTitle) {
			continue
		}

		typeStr := strconv.FormatInt(int64(mediaInfo.CateID), 10)
		media := &danmaku.Media{
			ID:           mediaInfo.RealShowID,
			Title:        mediaInfo.TempTitle,
			Desc:         mediaInfo.Info,
			InternalType: typeStr,
			Year:         int(year),
			Cover:        mediaInfo.ThumbURL,
			Platform:     danmaku.Youku,
		}
		media.MediaType(c)

		var eps []*danmaku.MediaEpisode
		if mediaInfo.Cats == "电影" {
			// 获取videoId
			vid := c.getVID(ctx, mediaInfo.RealShowID)
			if vid == "" {
				continue
			}
			eps = []*danmaku.MediaEpisode{
				{
					ID:        vid,
					Title:     mediaInfo.TempTitle,
					EpisodeID: mediaInfo.TempTitle,
				},
			}
		} else {
			// 剧集
			data := n.Nodes[0]
			if len(n.Nodes) > 1 {
				data = n.Nodes[1]
			}

			eps = make([]*danmaku.MediaEpisode, 0, len(data.Nodes))
			for _, epInfo := range data.Nodes {
				episodeID := epInfo.Data.ShowVideoStage
				if episodeID == "" || danmaku.InvalidEpTitle(epInfo.Data.Title) {
					continue
				}
				eps = append(eps, &danmaku.MediaEpisode{
					ID:        epInfo.Data.VideoID,
					Title:     epInfo.Data.Title,
					EpisodeID: episodeID,
				})
			}
		}
		media.Episodes = eps
		media.EpisodeCount = len(eps)

		result = append(result, media)
	}

	return result, nil
}

func (c *Client) GetDanmaku(ctx context.Context, id string) ([]*danmaku.StandardDanmaku, error) {
	info, _, err := c.videoInfo(ctx, id)
	if err != nil {
		return nil, err
	}

	duration, err := strconv.ParseFloat(info.Seconds, 64)
	if err != nil {
		return nil, err
	}

	return c.scrapeDanmaku(ctx, id, int(duration/60+1)), nil
}
