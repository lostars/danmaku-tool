package tencent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"

	"golang.org/x/sync/errgroup"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

type Client struct {
	danmaku.PlatformClient
	manager *danmaku.Manager
}

func init() {
	danmaku.RegisterPlatformFactory(danmaku.Tencent, newClient)
}

func newClient(_ context.Context, m *danmaku.Manager) (danmaku.Scraper, error) {
	c := &Client{manager: m}
	if ok := danmaku.InitPlatformClient(&c.PlatformClient, m.Config(), danmaku.Tencent); !ok {
		return nil, nil
	}
	return c, nil
}

func (c *Client) CheckEm() bool {
	return false
}

func (c *Client) Platform() danmaku.Platform {
	return danmaku.Tencent
}

func (c *Client) doSeriesRequest(ctx context.Context, cid, vid, pageID, pageContent string) (*SeriesResult, error) {
	seriesReqParam := SeriesReqParam{
		HasCache: 1,
		PageParams: SeriesReqPageParam{
			ReqFrom:        "web_vsite",
			PageID:         pageID,
			PageType:       "detail_operation",
			IDType:         "1",
			CID:            cid,
			VID:            vid,
			DetailPageType: "1",
			PageContext:    pageContent,
		},
	}
	jsonBytes, err := json.Marshal(seriesReqParam)
	if err != nil {
		return nil, err
	}
	// url 参数需要保留
	query := url.Values{
		"video_appid":       {"3000010"},
		"vversion_name":     {"8.2.96"},
		"vversion_platform": {"2"},
	}
	seriesAPI := "https://pbaccess.video.qq.com/trpc.universal_backend_service.page_server_rpc.PageServer/GetPageData?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, seriesAPI, bytes.NewReader(jsonBytes))
	if err != nil {
		return nil, err
	}
	c.setRequest(req)
	seriesResp, err := c.DoReq(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		utils.DrainBody(seriesResp.Body)
		_ = seriesResp.Body.Close()
	}()

	var seriesResult SeriesResult
	if err := utils.DecodeOKResp(seriesResp, &seriesResult); err != nil {
		return nil, err
	}
	return &seriesResult, nil
}

func (c *Client) series(ctx context.Context, cid string) ([]*SeriesItem, error) {
	// 获取剧集信息
	seriesResult, err := c.doSeriesRequest(ctx, cid, "", SeriesEPPageID, "")
	if err != nil {
		return nil, err
	}

	// 获取当前tab剧集信息
	data, err := seriesResult.series()
	if err != nil {
		return nil, err
	}
	eps := make([]*SeriesItem, 0, max(len(data), 64))
	eps = append(eps, data...)

	// 解析剧集信息，可能会有多个tab
	tabStr := seriesResult.Data.ModuleListData[0].ModuleData[0].ModuleParams.Tabs
	if tabStr == "" {
		utils.DebugLog(string(danmaku.Tencent), "series has no tabs", "cid", cid)
		return eps, nil
	}
	var tabs []SeriesTab
	if err := json.Unmarshal([]byte(tabStr), &tabs); err != nil {
		return nil, err
	}

	// 并发获取（限制并发数避免超长 tabs 如火影触发限流）
	var (
		mu sync.Mutex
		g  errgroup.Group
	)
	g.SetLimit(max(c.MaxWorker, 1))
	for _, tab := range tabs {
		if tab.Selected {
			continue
		}
		g.Go(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			tabSeries, e := c.doSeriesRequest(ctx, cid, "", SeriesEPPageID, tab.PageContext)
			if e != nil {
				utils.ErrorLog(string(danmaku.Tencent), e.Error())
				return nil
			}
			d, e := tabSeries.series()
			if e != nil {
				utils.ErrorLog(string(danmaku.Tencent), e.Error())
				return nil
			}
			mu.Lock()
			eps = append(eps, d...)
			mu.Unlock()
			return nil
		})
	}
	_ = g.Wait()

	// 重新排序
	slices.SortFunc(eps, func(a, b *SeriesItem) int {
		aVal, _ := strconv.ParseInt(a.ItemParams.Title, 10, 64)
		bVal, _ := strconv.ParseInt(b.ItemParams.Title, 10, 64)
		return cmp.Compare(aVal, bVal)
	})

	return eps, nil
}

func (c *Client) getDanmakuByVID(ctx context.Context, vid string) ([]*danmaku.StandardDanmaku, error) {
	param := map[string]string{
		"vid":            vid,
		"engine_version": "2.1.10",
	}
	configBytes, err := json.Marshal(param)
	if err != nil {
		return nil, err
	}
	const configAPI = "https://pbaccess.video.qq.com/trpc.barrage.custom_barrage.CustomBarrage/GetDMStartUpConfig"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, configAPI, bytes.NewReader(configBytes))
	if err != nil {
		return nil, err
	}
	c.setRequest(req)
	resp, err := c.DoReq(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	var segmentResult DanmakuSegmentResult
	if err := utils.DecodeOKResp(resp, &segmentResult); err != nil {
		return nil, err
	}
	segmentsLen := len(segmentResult.Data.SegmentIndex)
	if segmentsLen <= 0 {
		return nil, fmt.Errorf("no segments vid: %s", vid)
	}
	utils.DebugLog(string(danmaku.Tencent), "danmaku segments size", "size", segmentsLen, "vid", vid)

	items := make([]task, 0, segmentsLen)
	for _, v := range segmentResult.Data.SegmentIndex {
		items = append(items, task{vid: vid, segment: v.SegmentName})
	}

	return danmaku.FetchSegments(ctx, c.MaxWorker, items, func(ctx context.Context, t task) ([]*danmaku.StandardDanmaku, error) {
		return c.scrape(ctx, t.vid, t.segment)
	}, func(_ task, err error) {
		utils.ErrorLog(string(danmaku.Tencent), err.Error())
	}), nil
}

type task struct {
	vid     string
	segment string
}

func (c *Client) scrape(ctx context.Context, vid, segment string) ([]*danmaku.StandardDanmaku, error) {
	// https://dm.video.qq.com/barrage/segment/{vid}/{segment}
	api := "https://dm.video.qq.com/barrage/segment/" + vid + "/" + segment

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.DoReq(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	var danmakuResult DanmakuResult
	if err := utils.DecodeOKResp(resp, &danmakuResult); err != nil {
		return nil, err
	}

	result := make([]*danmaku.StandardDanmaku, 0, len(danmakuResult.BarrageList))
	for _, v := range danmakuResult.BarrageList {
		offset, err := strconv.ParseInt(v.TimeOffset, 10, 64)
		if err != nil {
			utils.ErrorLog(string(danmaku.Tencent), "invalid offset", "vid", vid, "offset", v.TimeOffset)
			continue
		}

		// 解析颜色（空字符串跳过 JSON 反序列化）
		mode := danmaku.NormalMode
		colorValue := danmaku.WhiteColor
		if v.ContentStyle != "" {
			var color DanmakuColorResult
			if err := json.Unmarshal([]byte(v.ContentStyle), &color); err == nil {
				switch color.Position {
				case 2:
					mode = danmaku.TopMode
				case 3:
					mode = danmaku.BottomMode
				}
				colorStr := color.Color
				if len(color.GradientColors) > 0 {
					colorStr = color.GradientColors[0]
				}
				if value, err := strconv.ParseUint(colorStr, 16, 32); err == nil {
					colorValue = int(value)
				}
			}
		}

		result = append(result, &danmaku.StandardDanmaku{
			Content:     v.Content,
			OffsetMills: offset,
			Mode:        mode,
			Color:       colorValue,
			Platform:    danmaku.Tencent,
		})
	}

	return result, nil
}

func (c *Client) setRequest(req *http.Request) {
	req.Header.Set("Cookie", c.Cookie)
	req.Header.Set("Origin", "https://v.qq.com/")
	req.Header.Set("Referer", "https://v.qq.com/")
	// 注意如果json请求不设置该请求头，则会导致部分接口异常返回400，哪怕参数全部正常。
	// 可能同一个接口，参数换一个值就不行了。
	if req.Method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
}

func (s *SeriesResult) series() ([]*SeriesItem, error) {
	// 返回结果检查
	if s.Ret != 0 {
		return nil, fmt.Errorf("series result: %v %s", s.Ret, s.Msg)
	}
	if len(s.Data.ModuleListData) == 0 {
		return nil, errors.New("empty ModuleListData")
	}
	d := s.Data.ModuleListData[0]
	if len(d.ModuleData) == 0 {
		return nil, errors.New("empty ModuleData")
	}

	piece := d.ModuleData[0].ItemDataLists.ItemData
	eps := make([]*SeriesItem, 0, len(piece))
	for i := range piece {
		eps = append(eps, &piece[i])
	}
	return eps, nil
}

func (c *Client) Media(ctx context.Context, id string) (*danmaku.Media, error) {
	infoResult, err := c.doSeriesRequest(ctx, id, "", SeriesInfoPageID, "")
	if err != nil {
		return nil, err
	}
	infoItems, err := infoResult.series()
	if err != nil {
		return nil, err
	}
	if len(infoItems) < 1 {
		return nil, fmt.Errorf("no base info found: %s", id)
	}
	info := infoItems[0].ItemParams

	year, _ := strconv.ParseInt(info.Year, 10, 64)
	media := &danmaku.Media{
		ID:           info.ReportCID,
		Title:        info.Title,
		InternalType: info.Type,
		Cover:        info.NewPicVt,
		Year:         int(year),
		Platform:     danmaku.Tencent,
	}
	media.MediaType(c)

	items, err := c.series(ctx, id)
	if err != nil {
		return nil, err
	}
	eps := make([]*danmaku.MediaEpisode, 0, len(items))
	for _, ep := range items {
		if !ep.validEP() {
			continue
		}
		eps = append(eps, &danmaku.MediaEpisode{
			ID:        ep.ItemParams.VID,
			EpisodeID: ep.ItemParams.Title,
			Title:     ep.Title(),
		})
	}
	media.Episodes = eps

	return media, nil
}
