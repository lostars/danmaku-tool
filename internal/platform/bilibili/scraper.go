package bilibili

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

func (c *Client) Scrape(ctx context.Context, realID string) error {
	if strings.HasPrefix(realID, "BV1") {
		// support BV
		return c.scrapeBV(ctx, realID)
	}

	// 比如 悠哉日常大王 第三季 就是一个单独的剧集 md28231846:ss36204
	// https://api.bilibili.com/pgc/view/web/season?ep_id=2231363 or season_id=12334
	var isEP bool
	epID := ""
	ssID := ""
	if after, ok := strings.CutPrefix(realID, "ep"); ok {
		isEP = true
		epID = after
	}
	if after, ok := strings.CutPrefix(realID, "ss"); ok {
		ssID = after
	}
	if epID == "" && ssID == "" {
		isEP = true
		// 默认为epId
		epID = realID
	}

	series, err := c.baseInfo(ctx, epID, ssID)
	if err != nil {
		return err
	}

	utils.InfoLog(string(danmaku.Bilibili), "scrape start", "id", realID)
	seasonIDStr := strconv.FormatInt(series.Result.SeasonID, 10)
	// savePath/{platform}/{ssid}/{epid}.xml : ./bilibili/1234/11234
	savePath := filepath.Join(c.manager.Config().SavePath, string(danmaku.Bilibili), seasonIDStr)

	// 顺序抓取每个ep的弹幕，并发抓取每个ep弹幕
	var epTitle string
	for _, ep := range series.Result.Episodes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		epIDStr := strconv.FormatInt(ep.EPID, 10)
		// 如果是ep则只抓取对应一集弹幕
		if isEP && epIDStr != epID {
			continue
		}

		// 排除掉预告，b站会把预告也放入其中
		if ep.SectionType == 1 {
			utils.DebugLog(string(danmaku.Bilibili), "scrape skipped because of section type of 1", "epId", ep.EPID)
			continue
		}

		epTitle = ep.Title
		serializer := &danmaku.SerializerData{
			EpisodeID:       epIDStr,
			SeasonID:        seasonIDStr,
			DurationInMills: ep.Duration,
			ResX:            ep.Dimension.Width,
			ResY:            ep.Dimension.Height,
			Platform:        danmaku.Bilibili,
			FullPath:        savePath,
			Filename:        epIDStr,
		}
		if err = c.manager.CheckFile(serializer); err != nil {
			utils.ErrorLog(string(danmaku.Bilibili), err.Error())
			continue
		}

		serializer.Data, err = c.GetDanmaku(ctx, epIDStr)
		if err != nil {
			utils.ErrorLog(string(danmaku.Bilibili), err.Error(), "epId", ep.EPID)
			continue
		}

		c.manager.WriteFile(serializer)
		utils.InfoLog(string(danmaku.Bilibili), "ep scraped done", "epId", ep.EPID, "size", len(serializer.Data))
	}

	t := series.Result.Title
	if isEP {
		t += epTitle
	}
	utils.InfoLog(string(danmaku.Bilibili), "danmaku scraped done", "title", t)

	return nil
}

func (c *Client) scrapeBV(ctx context.Context, bvid string) error {
	videoURL := "https://www.bilibili.com/video/" + bvid + "/"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, videoURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.DoReq(req)
	if err != nil {
		return err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	htmlContent := string(bodyBytes)

	cidMatches := bvCidRegex.FindStringSubmatch(htmlContent)
	if len(cidMatches) < 2 {
		utils.ErrorLog(string(danmaku.Bilibili), "can't parse video cid")
		return nil
	}
	// duration in mills
	durationMatches := bvDurationRegex.FindStringSubmatch(htmlContent)
	if len(durationMatches) < 2 {
		utils.ErrorLog(string(danmaku.Bilibili), "can't parse video duration")
		return nil
	}
	cid, err := strconv.ParseInt(cidMatches[1], 10, 64)
	if err != nil {
		utils.ErrorLog(string(danmaku.Bilibili), "can't parse video cid", "cid", cidMatches[1])
		return nil
	}
	duration, err := strconv.ParseInt(durationMatches[1], 10, 64)
	if err != nil {
		utils.ErrorLog(string(danmaku.Bilibili), "can't parse video duration", "duration", durationMatches[1])
		return nil
	}
	hwMatches := bvWHRegex.FindStringSubmatch(htmlContent)
	if len(hwMatches) < 3 {
		utils.ErrorLog(string(danmaku.Bilibili), "can't parse video width and height")
		return nil
	}
	width, err := strconv.ParseInt(hwMatches[1], 10, 64)
	if err != nil {
		utils.ErrorLog(string(danmaku.Bilibili), "can't parse video width", "width", hwMatches[1])
		return nil
	}
	height, err := strconv.ParseInt(hwMatches[2], 10, 64)
	if err != nil {
		utils.ErrorLog(string(danmaku.Bilibili), "can't parse video height", "height", hwMatches[2])
		return nil
	}

	// save file
	savePath := filepath.Join(c.manager.Config().SavePath, string(danmaku.Bilibili), bvid)
	serializer := &danmaku.SerializerData{
		EpisodeID:       bvid,
		SeasonID:        bvid,
		DurationInMills: duration,
		ResX:            int(width),
		ResY:            int(height),
		Platform:        danmaku.Bilibili,
		FullPath:        savePath,
		Filename:        bvid,
	}
	if err = c.manager.CheckFile(serializer); err != nil {
		utils.ErrorLog(string(danmaku.Bilibili), err.Error())
		return nil
	}

	serializer.Data = c.fetchDanmaku(ctx, cid, duration)
	c.manager.WriteFile(serializer)
	utils.InfoLog(string(danmaku.Bilibili), "bv scraped done", "bvid", bvid, "size", len(serializer.Data))

	return nil
}

func (c *Client) fetchDanmaku(ctx context.Context, cid, duration int64) []*danmaku.StandardDanmaku {
	segments := c.videoSegments(duration)
	items := make([]task, 0, segments)
	for seg := int64(1); seg <= segments; seg++ {
		items = append(items, task{cid: cid, segment: seg})
	}
	return danmaku.FetchSegments(ctx, c.MaxWorker, items, func(ctx context.Context, t task) ([]*danmaku.StandardDanmaku, error) {
		data, err := c.scrape(ctx, t.cid, 0, t.segment)
		if err != nil {
			return nil, err
		}
		standardData := make([]*danmaku.StandardDanmaku, 0, len(data))
		for _, d := range data {
			standardData = append(standardData, &danmaku.StandardDanmaku{
				Content:     d.Content,
				OffsetMills: int64(d.Progress),
				Mode:        int(d.Mode),
				Color:       int(d.Color),
				FontSize:    d.Fontsize,
			})
		}
		return standardData, nil
	}, func(t task, err error) {
		utils.ErrorLog(string(danmaku.Bilibili), err.Error(), "cid", t.cid, "segment", t.segment)
	})
}

var (
	bvCidRegex      = regexp.MustCompile(`"cid":(\d+),`)
	bvDurationRegex = regexp.MustCompile(`"timelength":(\d+),`)
	bvWHRegex       = regexp.MustCompile(`"width":(\d{4}),"height":(\d{4})`)
)

func (c *Client) videoSegments(durationInMills int64) int64 {
	videoDuration := durationInMills/1000 + 1
	if videoDuration%360 == 0 {
		return videoDuration / 360
	}
	return videoDuration/360 + 1
}

func (c *Client) Match(ctx context.Context, param danmaku.MatchParam) ([]*danmaku.Media, error) {
	keyword := param.Title
	data := make([]*danmaku.Media, 0, 10)

	// 分类搜索接口 搜索类型无法区分真人剧集和电影 因为都是 media_ft 并发搜索两类
	var (
		resFT, resBangumi *SearchResult
		errFT, errBangumi error
		wg                sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		resFT, errFT = c.searchByType(ctx, "media_ft", keyword)
	}()
	go func() {
		defer wg.Done()
		resBangumi, errBangumi = c.searchByType(ctx, "media_bangumi", keyword)
	}()
	wg.Wait()

	if errFT != nil && errBangumi != nil {
		return data, fmt.Errorf("bilibili search failed: ft=%w; bangumi=%w", errFT, errBangumi)
	}
	if errFT != nil {
		utils.DebugLog(string(danmaku.Bilibili), "media_ft search error", "error", errFT)
	}
	if errBangumi != nil {
		utils.DebugLog(string(danmaku.Bilibili), "media_bangumi search error", "error", errBangumi)
	}

	var items []searchResultItem
	if resFT != nil {
		items = append(items, resFT.Data.Result...)
	}
	if resBangumi != nil {
		items = append(items, resBangumi.Data.Result...)
	}
	if len(items) < 1 {
		return data, nil
	}

	cfg := c.manager.Config()
	for _, bangumi := range items {
		year := time.Unix(bangumi.PubTime, 0).Year()
		mediaID := strconv.FormatInt(bangumi.SeasonID, 10)
		matchParam := danmaku.InternalMatchParam{
			Title:   bangumi.Title,
			Year:    year,
			MediaID: mediaID,
		}
		match := param.Match(cfg, matchParam)
		if utils.DebugEnabled() {
			utils.DebugLog(string(danmaku.Bilibili), fmt.Sprintf("[%s] match [%s]: %v", bangumi.Title, param.Title, match))
		}
		if !match {
			continue
		}
		clearTitle := danmaku.ClearTitle(bangumi.Title)

		eps := make([]*danmaku.MediaEpisode, 0, len(bangumi.EPs))
		// 分两类处理
		/*
			1. 有EP信息 可能是剧集 也可能是电影不同的语言或配音版本
				只要不是电影类型都按照剧集处理
			2. 无EP信息 从url解析epId 则只可能是电影一类单视频
		*/
		if len(bangumi.EPs) > 0 {
			if isSeries(bangumi.MediaType) {
				for _, ep := range bangumi.EPs {
					if danmaku.InvalidEpTitle(ep.Title) {
						continue
					}
					// 排除预告
					if len(ep.Badges) > 0 && danmaku.InvalidEpTitle(ep.Badges[0].Text) {
						continue
					}
					eps = append(eps, &danmaku.MediaEpisode{
						ID: strconv.FormatInt(ep.ID, 10),
						// 外部需要依靠这个字段去匹配是EP几，需要正确赋值
						EpisodeID: ep.IndexTitle,
						Title:     ep.LongTitle,
					})
				}
			} else {
				for i, v := range bangumi.EPs {
					if danmaku.InvalidEpTitle(v.Title) {
						continue
					}
					eps = append(eps, &danmaku.MediaEpisode{
						ID:        strconv.FormatInt(v.ID, 10),
						EpisodeID: strconv.FormatInt(int64(i), 10),
						Title:     v.Title,
					})
				}
			}
		} else if bangumi.URL != "" {
			// https://www.bilibili.com/bangumi/play/ep747309?theme=movie
			str := strings.TrimPrefix(path.Base(bangumi.URL), "ep")
			str, _, _ = strings.Cut(str, "?")
			eps = append(eps, &danmaku.MediaEpisode{
				ID:        str,
				EpisodeID: clearTitle,
				Title:     clearTitle,
			})
		}

		typeStr := strconv.FormatInt(int64(bangumi.MediaType), 10)
		b := &danmaku.Media{
			ID:           mediaID,
			InternalType: typeStr,
			Desc:         bangumi.Desc,
			Title:        clearTitle,
			Cover:        bangumi.Cover,
			Episodes:     eps,
			EpisodeCount: len(eps),
			PubTime:      bangumi.PubTime,
			Year:         year,
			Platform:     danmaku.Bilibili,
		}
		b.MediaType(c)
		data = append(data, b)
	}

	return data, nil
}

func (c *Client) GetDanmaku(ctx context.Context, realID string) ([]*danmaku.StandardDanmaku, error) {
	series, err := c.baseInfo(ctx, realID, "")
	if err != nil {
		return nil, err
	}

	var result []*danmaku.StandardDanmaku
	for _, ep := range series.Result.Episodes {
		if strconv.FormatInt(ep.EPID, 10) != realID {
			continue
		}
		result = append(result, c.fetchDanmaku(ctx, ep.CID, ep.Duration)...)
	}

	utils.InfoLog(string(danmaku.Bilibili), "get danmaku done", "size", len(result))

	return result, nil
}
