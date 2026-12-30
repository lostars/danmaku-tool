package emby

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

type Client struct {
	httpClient       *http.Client
	user, token, url string
}

func init() {
	danmaku.RegisterMetadataFactory(danmaku.Emby, newClient)
}

func newClient(cfg *config.DanmakuConfig) (danmaku.MetadataService, error) {
	conf := cfg.Emby
	if conf.Token == "" || conf.User == "" || conf.URL == "" {
		utils.InfoLog(string(danmaku.Emby), "emby is not configured")
		return nil, nil
	}
	return &Client{
		httpClient: danmaku.NewHTTPClient(10*time.Second, 4),
		user:       conf.User,
		token:      conf.Token,
		url:        conf.URL,
	}, nil
}

func (c *Client) Source() danmaku.Source {
	return danmaku.Emby
}

func (c *Client) Ping(ctx context.Context) error {
	api := fmt.Sprintf("%s/emby/Users/%s", c.url, c.user)
	var result map[string]any
	if err := c.doEmbyGet(ctx, api, &result); err != nil {
		return fmt.Errorf("emby api test failed: %w", err)
	}
	return nil
}

func (c *Client) Year(ctx context.Context, name, seasonID string) (int, error) {
	types := Movie
	if seasonID != "" {
		types = Series
	}
	params := url.Values{
		"Fields":           {"ProductionYear", "Status", "EndDate", "BasicSyncInfo"},
		"IncludeItemTypes": {types},
		"Recursive":        {"true"},
		"SearchTerm":       {name},
		"Limit":            {"50"},
		"SortBy":           {"SortName"},
		"SortOrder":        {"Ascending"},
	}
	api := fmt.Sprintf("%s/emby/Users/%s/Items?%s", c.url, c.user, params.Encode())

	var result SearchResult
	if err := c.doEmbyGet(ctx, api, &result); err != nil {
		return 0, err
	}
	if len(result.Items) < 1 {
		return 0, nil
	}
	if len(result.Items) > 1 {
		utils.WarnLog(string(danmaku.Emby), "match more than 1 media", "name", name)
	}
	item := result.Items[0]
	switch item.Type {
	case Movie:
		return item.ProductionYear, nil
	case Series:
		year := item.ProductionYear
		if season, err := c.GetSeasons(ctx, item.ID, false); err == nil {
			for _, s := range season.Items {
				if strconv.FormatInt(int64(s.IndexNumber), 10) == seasonID {
					year = s.ProductionYear
					break
				}
			}
		}
		return year, nil
	default:
		return 0, nil
	}
}

func (c *Client) Episodes(ctx context.Context, id string) ([]*danmaku.MediaEpisode, error) {
	season, err := c.GetSeasons(ctx, id, true)
	if err != nil {
		return nil, err
	}
	result := make([]*danmaku.MediaEpisode, 0, len(season.Items))
	for _, ep := range season.Items {
		if ep.ParentIndexNumber == nil {
			continue
		}
		result = append(result, &danmaku.MediaEpisode{
			Title:     ep.SeriesName,
			EpisodeID: strconv.FormatInt(int64(ep.IndexNumber), 10),
			ID:        ep.ID,
			SeasonID:  *ep.ParentIndexNumber,
		})
	}

	return result, nil
}

type SearchResult struct {
	TotalRecordCount int     `json:"TotalRecordCount"`
	Items            []*Item `json:"Items"`
}

type Item struct {
	Name string `json:"Name"`
	ID   string `json:"Id"`
	// Continuing/Ended
	Status string `json:"Status"`
	// Season/Series/Movie
	Type           string `json:"Type"`
	ProductionYear int    `json:"ProductionYear"`
	EndDate        string `json:"EndDate"`

	// 季/集
	IndexNumber int `json:"IndexNumber"`
	// 父id，season id 0代表S0 这里用指针 nil表示无parentId
	ParentIndexNumber *int   `json:"ParentIndexNumber"`
	SeriesName        string `json:"SeriesName"`
}

const (
	Movie  = "Movie"
	Series = "Series"
)

func (c *Client) doEmbyGet(ctx context.Context, api string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Emby-Token", c.token)
	req.Header.Set("X-Emby-Client", "danmaku-tool")
	req.Header.Set("X-Emby-Device-Name", "danmaku-tool")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		utils.DrainBody(resp.Body)
		_ = resp.Body.Close()
	}()

	if err := utils.DecodeOKResp(resp, v); err != nil {
		return fmt.Errorf("emby failed: %s: %w", api, err)
	}
	return nil
}

func (c *Client) GetSeasons(ctx context.Context, id string, recursive bool) (*SearchResult, error) {
	params := url.Values{
		// 季节也有年份信息，一定要带上查询
		"Fields":    {"ProductionYear", "Status", "EndDate", "BasicSyncInfo"},
		"UserId":    {c.user},
		"Recursive": {strconv.FormatBool(recursive)},
	}

	api := fmt.Sprintf("%s/emby/Shows/%s/Seasons?%s", c.url, id, params.Encode())

	var result SearchResult
	return &result, c.doEmbyGet(ctx, api, &result)
}
