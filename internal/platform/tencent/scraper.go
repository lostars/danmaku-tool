package tencent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"

	"golang.org/x/sync/errgroup"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

func (c *Client) Match(ctx context.Context, param danmaku.MatchParam) ([]*danmaku.Media, error) {
	keyword := param.Title

	searchParam := SearchParam{
		Version:    "25101301",
		ClientType: 1,
		Query:      keyword,
		PageNum:    0,
		IsPrefetch: true,
		PageSize:   30,
		QueryFrom:  102,
		NeedQc:     true,
		ExtraInfo: SearchExtraInfo{
			IsNewMarkLabel:  "1",
			MultiTerminalPc: "1",
			ThemeType:       "1",
		},
	}

	paramBytes, err := json.Marshal(searchParam)
	if err != nil {
		return nil, err
	}
	const searchAPI = "https://pbaccess.video.qq.com/trpc.videosearch.mobile_search.MultiTerminalSearch/MbSearch?vversion_platform=2"
	searchReq, err := http.NewRequestWithContext(ctx, http.MethodPost, searchAPI, bytes.NewReader(paramBytes))
	if err != nil {
		return nil, err
	}
	c.setRequest(searchReq)

	resp, err := c.DoReq(searchReq)
	if err != nil {
		return nil, err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	var searchResult SearchResult
	if err := utils.DecodeOKResp(resp, &searchResult); err != nil {
		return nil, err
	}
	if searchResult.Ret != 0 {
		return nil, fmt.Errorf("search ret code: %v %s", searchResult.Ret, searchResult.Msg)
	}

	itemList := make([]SearchResultItem, 0, len(searchResult.Data.NormalList.ItemList)+16)
	if searchResult.Data.NormalList.ItemList != nil {
		itemList = append(itemList, searchResult.Data.NormalList.ItemList...)
	}
	for _, v := range searchResult.Data.AreaBoxList {
		// 有时候从normalList不出数据，需要从areaBoxList中获取
		if v.BoxID == "MainNeed" && v.ItemList != nil {
			itemList = append(itemList, v.ItemList...)
		}
	}

	// 数据去重
	data := make([]SearchResultItem, 0, len(itemList))
	seen := make(map[string]struct{}, len(itemList))
	for _, v := range itemList {
		if _, dup := seen[v.VideoInfo.Title]; dup {
			continue
		}
		data = append(data, v)
		seen[v.VideoInfo.Title] = struct{}{}
	}

	// 并发处理 循环中需要获取剧集列表 4并发已足够再高就会触发限流
	cfg := c.manager.Config()
	result := make([]*danmaku.Media, 0, len(data))
	var (
		mu sync.Mutex
		g  errgroup.Group
	)
	g.SetLimit(4)
	for _, v := range data {
		g.Go(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			// 非本站视频
			if !v.ValidEnName() {
				return nil
			}
			// 检查 status
			if v.VideoInfo.Status != 0 {
				utils.InfoLog(string(danmaku.Tencent), "media not online", "title", v.VideoInfo.Title)
				return nil
			}
			// 黑名单 基本都是外站视频
			if tencentExcludeRegex.MatchString(v.VideoInfo.SubTitle) {
				return nil
			}
			matchParam := danmaku.InternalMatchParam{
				Title:   v.VideoInfo.Title,
				Year:    v.VideoInfo.Year,
				MediaID: v.Doc.ID,
			}
			match := param.Match(cfg, matchParam)
			if utils.DebugEnabled() {
				utils.DebugLog(string(danmaku.Tencent), fmt.Sprintf("[%s] match [%s]: %v", v.VideoInfo.Title, param.Title, match))
			}
			if !match {
				return nil
			}

			eps := make([]*danmaku.MediaEpisode, 0, v.VideoInfo.SubjectDoc.VideoNum)
			// 非搜索模式或者电影才获取ep列表
			getEp := param.Mode != danmaku.Search || v.VideoInfo.VideoType == 1
			if getEp {
				seriesItems, e := c.series(ctx, v.Doc.ID)
				if e != nil {
					utils.ErrorLog(string(danmaku.Tencent), e.Error())
					return nil
				}
				for i, ep := range seriesItems {
					if ep.ItemParams.IsTrailer == "1" || ep.ItemParams.VID == "" {
						continue
					}
					epTitle := ep.ItemParams.CTitleOutput
					if epID, e := strconv.ParseInt(epTitle, 10, 64); e == nil {
						epTitle = strconv.FormatInt(epID, 10)
					}
					if epTitle == "" {
						epTitle = strconv.FormatInt(int64(i+1), 10)
					}
					eps = append(eps, &danmaku.MediaEpisode{
						ID:        ep.ItemParams.VID,
						EpisodeID: epTitle,
						Title:     ep.Title(),
					})
				}
			}

			epCount := v.VideoInfo.SubjectDoc.VideoNum
			if getEp {
				epCount = len(eps)
			}
			typeStr := strconv.FormatInt(int64(v.VideoInfo.VideoType), 10)
			media := &danmaku.Media{
				ID:           v.Doc.ID,
				InternalType: typeStr,
				Desc:         v.VideoInfo.Desc,
				Title:        v.VideoInfo.Title,
				Cover:        v.VideoInfo.ImgURL,
				Year:         v.VideoInfo.Year,
				Episodes:     eps,
				EpisodeCount: epCount,
				Platform:     danmaku.Tencent,
			}
			media.MediaType(c)

			mu.Lock()
			result = append(result, media)
			mu.Unlock()
			return nil
		})
	}
	_ = g.Wait()

	return result, nil
}

func (c *Client) GetDanmaku(ctx context.Context, id string) ([]*danmaku.StandardDanmaku, error) {
	return c.getDanmakuByVID(ctx, id)
}

func (c *Client) Scrape(ctx context.Context, idStr string) error {
	isVID := len(idStr) == 11
	cid := idStr
	// 是否只查询单集 如果是vid且获取到对应的cid，则只查询该ep
	onlyCurrentVID := false
	if isVID {
		// 反查cid 然后再继续查询剧集
		series, err := c.doSeriesRequest(ctx, "", idStr, SeriesInfoPageID, "")
		if err != nil {
			return err
		}
		infos, err := series.series()
		if err != nil {
			return err
		}
		if len(infos) == 0 {
			return fmt.Errorf("%s has no series info", idStr)
		}
		epCID := infos[0].ItemParams.ReportCID
		if epCID == "" {
			return fmt.Errorf("%s has no cid", idStr)
		}
		cid = epCID
		onlyCurrentVID = true
	}

	eps, err := c.series(ctx, cid)
	if err != nil {
		return err
	}
	if len(eps) == 0 {
		return nil
	}

	saveRoot := c.manager.Config().SavePath
	for _, ep := range eps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// 只获取对应ep数据
		if onlyCurrentVID && ep.ItemParams.VID != idStr {
			continue
		}
		if !ep.validEP() {
			continue
		}

		saveDir := filepath.Join(saveRoot, string(danmaku.Tencent), ep.ItemParams.CID)
		serializer := &danmaku.SerializerData{
			EpisodeID: ep.ItemParams.VID,
			SeasonID:  cid,
			Platform:  danmaku.Tencent,
			FullPath:  saveDir,
			Filename:  ep.ItemParams.VID,
		}
		if err = c.manager.CheckFile(serializer); err != nil {
			utils.ErrorLog(string(danmaku.Tencent), err.Error())
			continue
		}
		if v, parseErr := strconv.ParseInt(ep.ItemParams.Duration, 10, 64); parseErr == nil {
			serializer.DurationInMills = v * 1000
		} else {
			utils.ErrorLog(string(danmaku.Tencent), "duration is not number", "vid", ep.ItemParams.VID, "duration", ep.ItemParams.Duration)
		}

		serializer.Data, err = c.getDanmakuByVID(ctx, ep.ItemParams.VID)
		if err != nil {
			utils.ErrorLog(string(danmaku.Tencent), "get danmaku by vid error", "vid", ep.ItemParams.VID, "error", err)
			continue
		}

		c.manager.WriteFile(serializer)

		utils.InfoLog(string(danmaku.Tencent), "ep scraped done", "vid", ep.ItemParams.VID, "size", len(serializer.Data))
	}

	utils.InfoLog(string(danmaku.Tencent), "danmaku scraped done", "cid", cid)

	return nil
}
