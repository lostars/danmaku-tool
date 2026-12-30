package service

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/longbridgeapp/opencc"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
)

// DandanSourceMode dandan api 数据源接口
type DandanSourceMode interface {
	Match(ctx context.Context, param MatchParam) (*DanDanResult, error)
	SearchAnime(ctx context.Context, title string) *DanDanAnimeResult
	AnimeInfo(ctx context.Context, id string) (*DanDanAnimeInfoResult, error)
	GetDanmaku(ctx context.Context, param CommentParam) (*CommentResult, error)
	Mode() Mode
	Close() error
}

type Mode string

const (
	ModeRealTime Mode = "real_time"
	ModeFile     Mode = "file"
)

const (
	dandanServiceC           = "dandan_service"
	parallelConvertThreshold = 256
)

// Converter provides thread-safe Traditional/Simplified Chinese conversion.
type Converter struct {
	t2s atomic.Pointer[opencc.OpenCC]
	s2t atomic.Pointer[opencc.OpenCC]
}

func NewConverter() *Converter {
	return &Converter{}
}

// Init loads OpenCC dictionaries atomically so concurrent callers never race.
func (conv *Converter) Init() error {
	t2s, err := opencc.New("t2s")
	if err != nil {
		return err
	}
	s2t, err := opencc.New("s2t")
	if err != nil {
		return err
	}
	conv.t2s.Store(t2s)
	conv.s2t.Store(s2t)
	return nil
}

func (conv *Converter) ConvertComments(comments []Comment, mode int64) {
	if conv == nil || len(comments) == 0 || mode == 0 {
		return
	}
	var cc *opencc.OpenCC
	switch mode {
	case 1:
		cc = conv.t2s.Load()
	case 2:
		cc = conv.s2t.Load()
	}
	if cc == nil {
		return
	}

	start := time.Now()
	if len(comments) < parallelConvertThreshold {
		for i := range comments {
			if text, err := cc.Convert(comments[i].M); err == nil {
				comments[i].M = text
			} else {
				utils.ErrorLog(dandanServiceC, "comment convert error", "error", err)
			}
		}
	} else {
		workers := min(runtime.NumCPU(), len(comments))
		chunkSize := (len(comments) + workers - 1) / workers
		var wg sync.WaitGroup
		for i := range workers {
			startIndex := i * chunkSize
			if startIndex >= len(comments) {
				break
			}
			endIndex := min(startIndex+chunkSize, len(comments))
			wg.Add(1)
			go func(startIdx, endIdx int) {
				defer wg.Done()
				for j := startIdx; j < endIdx; j++ {
					if text, err := cc.Convert(comments[j].M); err == nil {
						comments[j].M = text
					} else {
						utils.ErrorLog(dandanServiceC, "comment convert error", "error", err)
					}
				}
			}(startIndex, endIndex)
		}
		wg.Wait()
	}
	utils.DebugLog(dandanServiceC, "comment convert done",
		"size", len(comments),
		"cost_ms", time.Since(start).Milliseconds())
}

func buildCommentResult(data []*danmaku.StandardDanmaku, conv *Converter, convertMode int64) *CommentResult {
	now := time.Now().Unix()
	comments := make([]Comment, len(data))
	for i, d := range data {
		comments[i] = Comment{
			CID: now,
			M:   d.Content,
			P:   d.GenDandanAttribute(),
		}
	}
	conv.ConvertComments(comments, convertMode)
	return &CommentResult{
		Count:    int64(len(comments)),
		Comments: comments,
	}
}

// NewDandanSource instantiates the configured DanDan API source mode.
func NewDandanSource(cfg *config.DanmakuConfig, manager *danmaku.Manager, conv *Converter) (DandanSourceMode, error) {
	switch Mode(cfg.DanDan.Mode) {
	case ModeRealTime:
		return NewRealTimeService(cfg, manager, conv)
	case ModeFile:
		return NewFileService(cfg, manager, conv)
	default:
		return nil, fmt.Errorf("dandan source mode not available: %s", cfg.DanDan.Mode)
	}
}

type CommentParam struct {
	From        int64 `form:"from"`
	WithRelated bool  `form:"withRelated"`
	Convert     int64 `form:"chConvert"`
	ID          int64
}

type MatchParam struct {
	FileName        string `json:"fileName"`
	FileSize        int64  `json:"fileSize"`
	MatchMod        string `json:"matchMod"` // fileNameOnly
	DurationSeconds int64  `json:"videoDuration"`
	FileHash        string `json:"fileHash"`
}

type DanDanResult struct {
	DanDanResultInfo
	// match result
	IsMatched bool    `json:"isMatched"`
	Matches   []Match `json:"matches"`
}

type DanDanResultInfo struct {
	Success      bool   `json:"success"`
	ErrorCode    int    `json:"errorCode"`
	ErrorMessage string `json:"errorMessage"`
}

type DanDanAnimeResult struct {
	DanDanResultInfo
	Anime []AnimeResult `json:"animes"`
}

type DanDanAnimeInfoResult struct {
	DanDanResultInfo
	Bangumi *AnimeResult `json:"bangumi"`
}

type AnimeResult struct {
	AnimeID      int64           `json:"animeId"`
	BangumiID    string          `json:"bangumiId"`
	AnimeTitle   string          `json:"animeTitle"`
	Type         string          `json:"type"`
	TypeDesc     string          `json:"typeDescription"`
	ImageURL     string          `json:"imageUrl"`
	StartDate    string          `json:"startDate"` // 2025-10-31T02:45:58.049Z
	EpisodeCount int             `json:"episodeCount"`
	Rating       int             `json:"rating"`
	Favorite     bool            `json:"isFavorited"`
	Episodes     []EpisodeResult `json:"episodes,omitempty"`
}

type EpisodeResult struct {
	SeasonID      string `json:"seasonId"`
	EpisodeID     int64  `json:"episodeId"`
	EpisodeTitle  string `json:"episodeTitle"`
	EpisodeNumber string `json:"episodeNumber"`
}

type Match struct {
	EpisodeID    int64  `json:"episodeId"` // 关键信息在于这个id，用于后续获取弹幕
	AnimeID      int    `json:"animeId"`
	AnimeTitle   string `json:"animeTitle"`
	EpisodeTitle string `json:"episodeTitle"`    // 第1话 天界的咲稻姬
	Type         string `json:"type"`            // tvseries
	TypeDesc     string `json:"typeDescription"` // TV动画
	Shift        int    `json:"shift"`
}

type CommentResult struct {
	Count    int64     `json:"count"`
	Comments []Comment `json:"comments"`
}

type Comment struct {
	CID int64  `json:"cid"`
	P   string `json:"p"`
	M   string `json:"m"`
}
