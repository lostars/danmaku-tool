package bilibili

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-co-op/gocron/v2"
	"google.golang.org/protobuf/proto"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

type wbiKeys struct {
	imgKey string
	subKey string
}

type Client struct {
	danmaku.PlatformClient
	manager *danmaku.Manager
	// 接口签名token信息，通过原子指针保证并发读写安全
	keys atomic.Pointer[wbiKeys]
}

func init() {
	danmaku.RegisterPlatformFactory(danmaku.Bilibili, newClient)
}

func newClient(ctx context.Context, m *danmaku.Manager) (danmaku.Scraper, error) {
	c := &Client{manager: m}
	if ok := danmaku.InitPlatformClient(&c.PlatformClient, m.Config(), danmaku.Bilibili); !ok {
		return nil, nil
	}
	// 启动期拉取 WBI Key 失败不应阻断平台及定时刷新任务注册（非搜索接口不依赖 WBI，定时任务可自愈）
	if err := c.setToken(ctx); err != nil {
		utils.ErrorLog(string(danmaku.Bilibili), "initial wbi token fetch failed", "error", err)
	}
	return c, nil
}

func (c *Client) CheckEm() bool {
	return true
}

func (c *Client) Media(ctx context.Context, id string) (*danmaku.Media, error) {
	series, err := c.baseInfo(ctx, "", id)
	if err != nil {
		return nil, err
	}

	eps := make([]*danmaku.MediaEpisode, 0, len(series.Result.Episodes))
	for _, ep := range series.Result.Episodes {
		if danmaku.InvalidEpTitle(ep.ShowTitle) {
			continue
		}
		eps = append(eps, &danmaku.MediaEpisode{
			ID:        strconv.FormatInt(ep.EPID, 10),
			EpisodeID: ep.Title,
			Title:     ep.ShowTitle,
		})
	}

	typeStr := strconv.FormatInt(int64(series.Result.Type), 10)
	result := &danmaku.Media{
		Episodes:     eps,
		ID:           strconv.FormatInt(series.Result.SeasonID, 10),
		Title:        series.Result.Title,
		Desc:         series.Result.Title,
		Cover:        series.Result.Cover,
		InternalType: typeStr,
		Platform:     danmaku.Bilibili,
	}
	result.MediaType(c)

	return result, nil
}

func (c *Client) CreateJob(scheduler gocron.Scheduler) error {
	if c.Disabled {
		return nil
	}
	cron := gocron.CronJob(fmt.Sprintf("TZ=%s 1 1 * * *", c.manager.Config().Timezone), false)
	_, err := scheduler.NewJob(cron, gocron.NewTask(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := c.setToken(ctx); err != nil {
			utils.ErrorLog(string(danmaku.Bilibili), "refresh token error", "error", err)
		} else {
			utils.InfoLog(string(danmaku.Bilibili), "refresh token done")
		}
	}))
	return err
}

func (c *Client) Platform() danmaku.Platform {
	return danmaku.Bilibili
}

func (c *Client) searchByType(ctx context.Context, searchType, keyword string) (*SearchResult, error) {
	const api = "https://api.bilibili.com/x/web-interface/wbi/search/type?"
	params := url.Values{
		"search_type": {searchType},
		"page":        {"1"},
		"page_size":   {"30"},
		"platform":    {"pc"},
		"highlight":   {"1"},
		"keyword":     {keyword},
	}
	params, err := c.sign(params)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+params.Encode(), nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Cookie", c.Cookie)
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
	if result.Code != 0 {
		return nil, fmt.Errorf("searchByType: %v %s", result.Code, result.Message)
	}

	return &result, nil
}

func (c *Client) baseInfo(ctx context.Context, epID, ssID string) (*SeriesInfo, error) {
	params := url.Values{}
	if epID != "" {
		params.Add("ep_id", epID)
	}
	if ssID != "" {
		params.Add("season_id", ssID)
	}

	api := "https://api.bilibili.com/pgc/view/web/season?" + params.Encode()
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

	var series SeriesInfo
	if err := utils.DecodeOKResp(resp, &series); err != nil {
		return nil, err
	}
	if series.Code != 0 {
		return nil, fmt.Errorf("season resp error code: %v, message: %s", series.Code, series.Message)
	}
	return &series, nil
}

func (c *Client) scrape(ctx context.Context, oid, pid, segmentIndex int64) ([]*DanmakuElem, error) {
	params := url.Values{
		"type":          {"1"},
		"oid":           {strconv.FormatInt(oid, 10)},
		"pid":           {strconv.FormatInt(pid, 10)},
		"segment_index": {strconv.FormatInt(segmentIndex, 10)},
	}
	api := "https://api.bilibili.com/x/v2/dm/web/seg.so?" + params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("Cookie", c.Cookie)

	resp, err := c.DoReq(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("scrape segment status: %s", resp.Status)
	}

	// 没有权限会返回json 400错误，但是status=200
	contentType := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(contentType, "application/octet-stream") {
		if strings.HasPrefix(contentType, "application/json") {
			raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
			if readErr != nil {
				return nil, fmt.Errorf("read error response: %w", readErr)
			}
			return nil, fmt.Errorf("bilibili segment error: %s", string(raw))
		}
		return nil, fmt.Errorf("unknown content-type: %s", contentType)
	}

	gzipReader, err := gzip.NewReader(resp.Body)
	if err != nil {
		return nil, err
	}
	defer utils.SafeClose(gzipReader)

	rawBytes, err := io.ReadAll(gzipReader)
	if err != nil {
		return nil, err
	}
	reply := &DmSegMobileReply{}
	if err := proto.Unmarshal(rawBytes, reply); err != nil {
		return nil, err
	}
	return reply.GetElems(), nil
}

type task struct {
	cid     int64
	segment int64
}
