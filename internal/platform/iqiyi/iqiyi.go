package iqiyi

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/andybalholm/brotli"
	"google.golang.org/protobuf/proto"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

type Client struct {
	danmaku.PlatformClient
	manager *danmaku.Manager
}

func init() {
	danmaku.RegisterPlatformFactory(danmaku.Iqiyi, newClient)
}

func newClient(_ context.Context, m *danmaku.Manager) (danmaku.Scraper, error) {
	c := &Client{manager: m}
	if ok := danmaku.InitPlatformClient(&c.PlatformClient, m.Config(), danmaku.Iqiyi); !ok {
		return nil, nil
	}
	return c, nil
}

func (c *Client) CheckEm() bool {
	return false
}

func (c *Client) Platform() danmaku.Platform {
	return danmaku.Iqiyi
}

/*
	爱奇艺是 使用 albumId 和 tvId，使用转换方法都能转成数字id
	https://www.iqiyi.com/v_19rrk2gwkw.html v_ 后面字符串就是 tvId
	https://www.iqiyi.com/a_19rrk2hct9.html a_ 后面就是 albumId

	电影 albumId 和 tvId 的数字id是相同的
	同时保存弹幕文件使用的是数字id
*/

func (c *Client) videoBaseInfo(ctx context.Context, tvID int64) (*VideoBaseInfoResult, error) {
	// https://cmts.iqiyi.com/bullet/11/00/103411100_60_1_d5a87c30.br
	// https://pcw-api.iqiyi.com/video/video/baseinfo/103411100 视频信息
	baseInfoAPI := "https://pcw-api.iqiyi.com/video/video/baseinfo/" + strconv.FormatInt(tvID, 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseInfoAPI, nil)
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

	var baseInfo VideoBaseInfoResult
	if err = utils.DecodeOKResp(resp, &baseInfo); err != nil {
		utils.ErrorLog(string(danmaku.Iqiyi), err.Error())
		return nil, err
	}
	if !baseInfo.success() {
		return nil, fmt.Errorf("base info fail code: %s", baseInfo.Code)
	}
	return &baseInfo, nil
}

func (c *Client) scrapeDanmaku(ctx context.Context, baseInfo *VideoBaseInfoResult, tvID int64) []*danmaku.StandardDanmaku {
	duration := baseInfo.Data.DurationSec
	segmentsLen := duration/segmentInterval + 1

	items := make([]task, 0, segmentsLen)
	for i := 1; i <= segmentsLen; i++ {
		items = append(items, task{tvID: baseInfo.Data.TVID, segment: i})
	}
	return danmaku.FetchSegments(ctx, c.MaxWorker, items, func(ctx context.Context, t task) ([]*danmaku.StandardDanmaku, error) {
		return c.scrape(ctx, t.tvID, t.segment)
	}, func(t task, err error) {
		utils.ErrorLog(string(danmaku.Iqiyi), "scrape segment error", "tvId", tvID, "segment", t.segment, "error", err)
	})
}

type task struct {
	tvID    int64
	segment int
}

func (c *Client) scrape(ctx context.Context, tvID int64, segment int) ([]*danmaku.StandardDanmaku, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, buildSegmentURL(tvID, segment), nil)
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
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("scrape danmaku error: %s", resp.Status)
	}

	body, err := io.ReadAll(brotli.NewReader(resp.Body))
	if err != nil {
		return nil, err
	}
	danmu := &Danmu{}
	if err := proto.Unmarshal(body, danmu); err != nil {
		return nil, err
	}
	if danmu.Code != "A00000" {
		return nil, fmt.Errorf("tvId: %d scrape fail, segment: %d", tvID, segment)
	}

	result := make([]*danmaku.StandardDanmaku, 0, len(danmu.Entry)*4)
	for _, b := range danmu.Entry {
		for _, info := range b.BulletInfo {
			offsetInSeconds, err := strconv.ParseFloat(info.ShowTime, 64)
			if err != nil {
				continue
			}
			colorValue := danmaku.WhiteColor
			if value, err := strconv.ParseUint(info.Color, 16, 32); err == nil {
				colorValue = int(value)
			}
			result = append(result, &danmaku.StandardDanmaku{
				Content:     info.Content,
				Color:       colorValue,
				OffsetMills: int64(offsetInSeconds * 1000),
				Mode:        danmaku.NormalMode,
			})
		}
	}

	return result, nil
}

func (c *Client) Media(ctx context.Context, id string) (*danmaku.Media, error) {
	_, errNumber := strconv.ParseInt(id, 10, 64)
	tvIDBytes, err := base64.StdEncoding.DecodeString(id)
	if errNumber != nil && err == nil {
		tvID, _ := strconv.ParseInt(string(tvIDBytes), 10, 64)
		baseInfo, err := c.videoBaseInfo(ctx, tvID)
		if err != nil {
			return nil, err
		}
		if !baseInfo.success() {
			return nil, fmt.Errorf("get base info fail: %s", baseInfo.Code)
		}
		typeStr := strconv.FormatInt(int64(baseInfo.Data.ChannelID), 10)
		media := &danmaku.Media{
			ID:           id,
			Title:        baseInfo.Data.Name,
			Cover:        baseInfo.Data.ImageURL,
			Platform:     danmaku.Iqiyi,
			InternalType: typeStr,
			Desc:         baseInfo.Data.Description,
			Episodes: []*danmaku.MediaEpisode{
				{
					ID:        id,
					Title:     baseInfo.Data.Name,
					EpisodeID: "1",
				},
			},
		}
		media.MediaType(c)
		return media, nil
	}

	nowTime := time.Now().UnixMilli()
	params := url.Values{
		"album_id":    {id},
		"timestamp":   {strconv.FormatInt(nowTime, 10)},
		"src":         {"lw"},
		"user_id":     {""},
		"vip_status":  {"0"},
		"vip_type":    {"-1"},
		"auth_cookie": {""},
		"device_id":   {"72ce31e05a23b91ad92d36554614ec88"},
		"app_version": {"13.111.23635"},
		"scale":       {"200"},
	}
	params.Set("sign", c.sign(params))

	api := "https://mesh.if.iqiyi.com/tvg/v2/selector?" + params.Encode()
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

	var album AlbumInfoResult
	if err := utils.DecodeOKResp(resp, &album); err != nil {
		return nil, err
	}
	if album.StatusCode != 0 {
		return nil, fmt.Errorf("error: %d %s %s", album.StatusCode, album.Msg, id)
	}
	if len(album.Data.Videos.FeaturePaged) < 1 {
		return nil, fmt.Errorf("%s no videos", id)
	}

	eps := make([]*danmaku.MediaEpisode, 0, max(album.Data.Videos.FeatureCount, len(album.Data.Videos.FeaturePaged)))
	var baseInfo *VideoBaseInfoResult
	for _, epValues := range album.Data.Videos.FeaturePaged {
		for _, ep := range epValues {
			epMatches := tvIDRegex.FindStringSubmatch(ep.PlayURL)
			if len(epMatches) < 2 {
				continue
			}
			// 过滤掉预告
			if ep.PageURL == "" {
				continue
			}
			// 过滤花絮
			if ep.AlbumOrder >= 1000000 {
				continue
			}
			if danmaku.InvalidEpTitle(ep.Title) {
				continue
			}
			if baseInfo == nil {
				tvID, _ := strconv.ParseInt(epMatches[1], 10, 64)
				baseInfo, _ = c.videoBaseInfo(ctx, tvID)
			}
			eps = append(eps, &danmaku.MediaEpisode{
				ID:        epMatches[1],
				EpisodeID: strconv.FormatInt(int64(ep.AlbumOrder), 10),
				Title:     ep.Title,
			})
		}
	}

	if baseInfo == nil || !baseInfo.success() {
		return nil, fmt.Errorf("%s fail to get album info", id)
	}

	typeStr := strconv.FormatInt(int64(baseInfo.Data.ChannelID), 10)
	result := &danmaku.Media{
		Title:        baseInfo.Data.AlbumName,
		InternalType: typeStr,
		ID:           id,
		Desc:         baseInfo.Data.Description,
		Cover:        baseInfo.Data.AlbumImageURL,
		Episodes:     eps,
		Platform:     danmaku.Iqiyi,
	}
	result.MediaType(c)

	return result, nil
}
