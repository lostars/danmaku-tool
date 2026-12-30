package youku

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-co-op/gocron/v2"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

type authTokens struct {
	token    string
	tokenEnc string
	cna      string
}

type Client struct {
	danmaku.PlatformClient
	manager *danmaku.Manager
	tokens  atomic.Pointer[authTokens]
	// 用于解析301请求 Location
	redirectHTTPClient *http.Client
}

func init() {
	danmaku.RegisterPlatformFactory(danmaku.Youku, newClient)
}

func newClient(ctx context.Context, m *danmaku.Manager) (danmaku.Scraper, error) {
	c := &Client{manager: m}
	if ok := danmaku.InitPlatformClient(&c.PlatformClient, m.Config(), danmaku.Youku); !ok {
		return nil, nil
	}
	c.redirectHTTPClient = &http.Client{
		Timeout:   10 * time.Second,
		Transport: c.HTTPClient.Transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	// 启动期拉取 Token 失败不应阻断平台及定时刷新任务注册，确保定时任务可自动恢复
	if err := c.refreshToken(ctx); err != nil {
		utils.ErrorLog(string(danmaku.Youku), "initial token fetch failed", "error", err)
	}
	return c, nil
}

func (c *Client) CheckEm() bool {
	return false
}

func (c *Client) CreateJob(scheduler gocron.Scheduler) error {
	if c.Disabled {
		return nil
	}
	cron := gocron.CronJob(fmt.Sprintf("TZ=%s 0 */%d * * *", c.manager.Config().Timezone, tokenExpireInHours), false)
	_, err := scheduler.NewJob(cron, gocron.NewTask(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := c.refreshToken(ctx); err != nil {
			utils.ErrorLog(string(danmaku.Youku), "refresh token error", "error", err)
		} else {
			utils.InfoLog(string(danmaku.Youku), "refresh token done")
		}
	}))
	return err
}

func (c *Client) Platform() danmaku.Platform {
	return danmaku.Youku
}

/*
	优酷的视频url格式  链接中带视频vid
	https://v.youku.com/v_show/id_XMTA3MDAzODEy.html?s=cc07361a962411de83b1
	XMTA3MDAzODEy 是vid, cc07361a962411de83b1 则是 show_id
	show_id则是从视频页面 window.__PAGE_CONF__ 获取，是一个json结构
*/

func (c *Client) videoInfo(ctx context.Context, vid string) (*VideoInfoFromHTML, *ShowInfoFromHTML, error) {
	videoURL := fmt.Sprintf("https://v.youku.com/v_show/id_%s.html", vid)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, videoURL, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := c.DoReq(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	htmlContent := string(bodyBytes)

	// show info
	showMatches := videoRegex.FindStringSubmatch(htmlContent)
	if len(showMatches) < 2 {
		return nil, nil, fmt.Errorf("%s match show info json fail from html", vid)
	}
	var showInfo ShowInfoFromHTML
	if err := json.Unmarshal([]byte(showMatches[1]), &showInfo); err != nil {
		return nil, nil, err
	}

	// base info
	matches := pageRegex.FindStringSubmatch(htmlContent)
	if len(matches) < 2 {
		return nil, nil, fmt.Errorf("%s match json fail from html", vid)
	}
	var info VideoInfoFromHTML
	if err := json.Unmarshal([]byte(matches[1]), &info); err != nil {
		return nil, nil, err
	}

	return &info, &showInfo, nil
}

func (c *Client) scrapeDanmaku(ctx context.Context, vid string, segmentsLen int) []*danmaku.StandardDanmaku {
	items := make([]task, 0, segmentsLen)
	for i := 1; i <= segmentsLen; i++ {
		items = append(items, task{vid: vid, segment: i})
	}
	return danmaku.FetchSegments(ctx, c.MaxWorker, items, func(ctx context.Context, t task) ([]*danmaku.StandardDanmaku, error) {
		return c.scrape(ctx, t.vid, t.segment)
	}, func(t task, err error) {
		utils.ErrorLog(string(danmaku.Youku), "scrape segment error", "vid", t.vid, "segment", t.segment, "error", err)
	})
}

type task struct {
	vid     string
	segment int
}

func (c *Client) scrape(ctx context.Context, vid string, segment int) ([]*danmaku.StandardDanmaku, error) {
	params := map[string]any{
		"vid": vid,
		"mat": segment,
	}
	query, data, tk, err := c.sign(params, danmakuList)
	if err != nil {
		return nil, err
	}
	fullURL := fmt.Sprintf("https://acs.youku.com/h5/%s/1.0/?%s", danmakuList.api, query.Encode())

	formData := url.Values{}
	formData.Set("data", data)
	reqBody := formData.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, strings.NewReader(reqBody))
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
		return nil, errors.New(strings.Join(apiResult.Ret, "|"))
	}
	var danmakuResult DanmakuResult
	if err := json.Unmarshal([]byte(apiResult.Data.Result), &danmakuResult); err != nil {
		return nil, err
	}

	result := make([]*danmaku.StandardDanmaku, 0, len(danmakuResult.Data.Result))
	for _, d := range danmakuResult.Data.Result {
		standard := &danmaku.StandardDanmaku{
			Content:     d.Content,
			Mode:        danmaku.NormalMode,
			OffsetMills: d.PlayAt,
			Platform:    danmaku.Youku,
			Color:       danmaku.WhiteColor,
			FontSize:    25,
		}
		if d.Property != "" {
			var property DanmakuPropertyResult
			if json.Unmarshal([]byte(d.Property), &property) == nil {
				standard.Color = property.Color
				switch property.Pos {
				case 1:
					standard.Mode = danmaku.TopMode
				case 2:
					standard.Mode = danmaku.BottomMode
				}
			}
		}
		result = append(result, standard)
	}

	return result, nil
}

func (c *Client) getVID(ctx context.Context, showID string) string {
	// https://v.youku.com/video?s=ecba3364afbe46aaa122 会 302 到视频地址
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://v.youku.com/video?s="+showID, nil)
	if err != nil {
		utils.ErrorLog(string(danmaku.Youku), "build get vid req fail", "error", err)
		return ""
	}
	resp, err := c.redirectHTTPClient.Do(req)
	if err != nil {
		utils.ErrorLog(string(danmaku.Youku), "get vid req fail", "error", err)
		return ""
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	location := resp.Header.Get("Location")
	// /v_show/id_XNjM2OTM4MjY0NA==.html?s=ecba3364afbe46aaa122
	matches := matchVIDRegex.FindStringSubmatch(location)
	if len(matches) > 1 {
		return matches[1]
	}
	utils.ErrorLog(string(danmaku.Youku), "get vid match fail", "location", location)
	return ""
}

func (c *Client) Media(ctx context.Context, showID string) (*danmaku.Media, error) {
	vid := c.getVID(ctx, showID)
	if vid == "" {
		return nil, fmt.Errorf("%s show get vid fail", showID)
	}
	baseInfo, showInfo, err := c.videoInfo(ctx, vid)
	if err != nil {
		return nil, fmt.Errorf("%s show get video info fail: %w", showID, err)
	}

	eps := make([]*danmaku.MediaEpisode, 0, 64)
moduleLoop:
	for _, module := range showInfo.ModuleList {
		if module.Type != 10001 {
			continue
		}
		for _, component := range module.Components {
			if component.ItemList == nil {
				continue
			}
			// 10013剧集 10311电影
			// 电影不同语言版本的showId相同 字符vid相同，只有数字vid是不同的
			if component.Type != 10013 && component.Type != 10311 {
				continue
			}
			for _, ep := range component.ItemList {
				if danmaku.InvalidEpTitle(ep.Title) {
					continue
				}
				// 可能有广告
				if ep.Mark.Text == "推荐" {
					continue
				}
				eps = append(eps, &danmaku.MediaEpisode{
					Title:     ep.Title,
					EpisodeID: strconv.FormatInt(int64(ep.StageIndex), 10),
					ID:        ep.ActionValue,
				})
			}

			break moduleLoop
		}
	}

	media := &danmaku.Media{
		ID:    baseInfo.ShowID,
		Title: baseInfo.ShowName,
		// 从html返回的json中cateId 和 接口返回的 cateId 不一致 这里暂时不返回
		InternalType: "",
		Cover:        showInfo.PageMap.Extra.ShowImgV,
		Platform:     danmaku.Youku,
		Episodes:     eps,
	}
	media.MediaType(c)

	return media, nil
}
