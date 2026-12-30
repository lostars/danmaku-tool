package iqiyi

import (
	"regexp"
	"strconv"
	"strings"

	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

var (
	tvIDRegex     = regexp.MustCompile(`^qips://.*tvid=(\d+);`)
	albumRegex    = regexp.MustCompile(`albumid=(\d+);`)
	epNumberRegex = regexp.MustCompile(`(\d+)集(全)*`)
)

type VideoBaseInfoResult struct {
	Code string `json:"code"` // A00000 成功
	Data struct {
		TVID          int64  `json:"tvId"`
		ChannelID     int    `json:"channelId"`
		AlbumID       int64  `json:"albumId"`
		AlbumName     string `json:"albumName"`
		Description   string `json:"description"`
		AlbumImageURL string `json:"albumImageUrl"`
		ImageURL      string `json:"imageUrl"`
		Name          string `json:"name"`        // 武林外传第62集
		VideoCount    int    `json:"videoCount"`  // 剧集集数
		DurationSec   int    `json:"durationSec"` // 视频长度 s
		Order         int    `json:"order"`       // 排序 和集数对应
	} `json:"data"`
}

func (v *VideoBaseInfoResult) success() bool {
	return v.Code == "A00000"
}

type SearchResult struct {
	Code int `json:"code"`
	Data struct {
		RealQuery string           `json:"realQuery"`
		Terms     []string         `json:"terms"`
		Templates []SearchTemplate `json:"templates"`
	} `json:"data"`
}

func (c *Client) Type(internalType string) danmaku.MediaType {
	channel := parseChannel(internalType)
	if channel == "" {
		return ""
	}
	if channel == "1" {
		return danmaku.Movie
	}
	return danmaku.Series
}

func parseChannel(internalType string) string {
	// channel格式: 动漫,4
	if _, err := strconv.ParseInt(internalType, 10, 64); err == nil {
		return internalType
	}
	_, channel, ok := strings.Cut(internalType, ",")
	if !ok || strings.ContainsRune(channel, ',') {
		utils.ErrorLog(string(danmaku.Iqiyi), "invalid format channel", "channel", internalType)
		return ""
	}
	return channel
}

func (c *Client) TypeDesc(internalType string) string {
	return typeDescMap[parseChannel(internalType)]
}

var typeDescMap = map[string]string{
	"4": "动漫",
	"3": "纪录片",
	"1": "电影",
	"2": "电视剧",
	"7": "综艺",
}

func (s SearchTemplate) validTemplate() bool {
	switch s.Template {
	case 101, 102, 103, 112:
		return true
	}
	return false
}

type SearchTemplate struct {
	S3        string `json:"s3"`       // 剧集类型展示 template说明
	Template  int    `json:"template"` // 101=剧集 电影=103
	AlbumInfo struct {
		Channel      string `json:"channel"`
		SiteID       string `json:"siteId"`       // 站点id miguvideo iqiyi 可以用于过滤非本站视频
		Introduction string `json:"introduction"` // 简介
		Img          string `json:"img"`
		// 电影存放的是tvId 剧集则是第一集的tvId 格式：剧集里这个字段一样
		// qips://tvid=1625689363120100;vid=401ee768727dbc42c41286bfa24c8715;ischarge=true;vtype=0;ht=2;lt=2;
		// 剧集的playUrl 能解析到 albumId
		// qips://tvid=7726962800722900;vid=42b9d564e33c95534a44826bc8f246d3;ischarge=false;vtype=0;fid=1532638122874101;ht=0;lt=3;albumid=1532638122874101;
		PlayURL  string `json:"playUrl"`
		Subtitle string `json:"subtitle"` // 年份 2002
		Title    string `json:"title"`

		// 以下是剧集返回
		TotalNumber int `json:"totalNumber"` // 集数
		Videos      []struct {
			DurationInMills int    `json:"duration"` // ms时长
			Number          string `json:"number"`   // 剧集编号 1
			Subtitle        string `json:"subtitle"` // 集副标题
			Title           string `json:"title"`
			PlayURL         string `json:"playUrl"`
		} `json:"videos"`

		// 以下是单个视频返回
		DurationInMills int `json:"duration"` // ms时长 单个视频才返回
	} `json:"albumInfo"`
	// 以下是聚合类型数据
	IntentName       string `json:"intentName"` // 伍六七作品
	IntentAlbumInfos []struct {
		Channel          string `json:"channel"` // 动漫,4
		Title            string `json:"title"`
		Img              string `json:"img"`
		PromptDesc       string `json:"promptDesc"`
		PlayURL          string `json:"playUrl"`
		SiteID           string `json:"siteId"`
		Superscript      string `json:"superscript"`      // 年份
		SubscriptContent string `json:"subscriptContent"` // 电影评分或者剧集数
	} `json:"intentAlbumInfos"`
}

func (v *SearchResult) success() bool {
	return v.Code == 0
}

type AlbumInfoResult struct {
	Msg        string `json:"msg"`
	StatusCode int    `json:"status_code"`
	Timestamp  int64  `json:"timestamp"`
	Data       struct {
		EntityID int64 `json:"entity_id"`
		Videos   struct {
			FeatureCount int `json:"feature_count"`
			FeaturePaged map[string][]struct {
				AlbumOrder int    `json:"album_order"`
				Title      string `json:"title"`
				SubTitle   string `json:"subtitle"`
				// qips://ischarge=False;tvid=13777730200; 可解析出tvid
				PlayURL string `json:"play_url"`
				// https://www.iqiyi.com/v_19rxbvawhg.html
				PageURL string `json:"page_url"`
			} `json:"feature_paged"`
		} `json:"videos"`
	} `json:"data"`
}
