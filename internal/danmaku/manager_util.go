package danmaku

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/utils"
)

const managerUtilC = "manager_util"

func MergeDanmaku(dms []*StandardDanmaku, mergedInMills, durationInMills int64) []*StandardDanmaku {
	if len(dms) == 0 {
		return dms
	}
	if mergedInMills <= 0 {
		utils.DebugLog(managerUtilC, "no merge mills set when merge danmaku")
		return dms
	}
	start := time.Now()
	var initBuckets int64
	if durationInMills > 0 {
		initBuckets = durationInMills/mergedInMills + 1
	} else {
		utils.DebugLog(managerUtilC, "no duration mills set when merge danmaku")
		initBuckets = 7200 // 2h
	}
	if initBuckets > int64(len(dms)) {
		initBuckets = int64(len(dms))
	}
	bucketHint := max(int64(len(dms))/max(initBuckets, 1)+1, 4)

	buckets := make(map[int64]map[string]struct{}, initBuckets)
	result := make([]*StandardDanmaku, 0, len(dms))

	for _, d := range dms {
		bid := d.OffsetMills / mergedInMills // 所属时间桶

		curBucket, ok := buckets[bid]
		if !ok {
			curBucket = make(map[string]struct{}, bucketHint)
			buckets[bid] = curBucket
		}

		// 检查当前桶和前一个桶是否出现过（跨桶重复处理）
		if _, dup := curBucket[d.Content]; dup {
			continue
		}
		if prevBucket, ok := buckets[bid-1]; ok {
			if _, dup := prevBucket[d.Content]; dup {
				continue
			}
		}

		result = append(result, d)
		curBucket[d.Content] = struct{}{}
	}

	utils.DebugLog(managerUtilC, "danmaku merged", "before", len(dms), "after", len(result), "cost_ms", time.Since(start).Milliseconds())

	return result
}

func (d *StandardDanmaku) GenDandanAttribute(text ...string) string {
	var stackBuf [64]byte
	buf := stackBuf[:0]
	buf = strconv.AppendFloat(buf, float64(d.OffsetMills)/1000, 'f', 2, 64)
	buf = append(buf, ',')
	buf = strconv.AppendInt(buf, int64(d.Mode), 10)
	buf = append(buf, ',')
	buf = strconv.AppendInt(buf, int64(d.Color), 10)
	// 该字段在dandan api中为用户id，注意SenPlayer中该字段必须返回，且为int
	// 但在某些web js插件中该字段又未处理，所以这里依旧按照dandan api定义，返回0
	buf = append(buf, ',', '0')
	for _, t := range text {
		buf = append(buf, ',')
		buf = append(buf, t...)
	}
	return string(buf)
}

const defaultUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36"

func (p *PlatformClient) DoReq(req *http.Request) (*http.Response, error) {
	ua := p.ua
	if ua == "" {
		ua = defaultUA
	}
	req.Header.Set("User-Agent", ua)
	return p.HTTPClient.Do(req)
}

var (
	SeriesRegex        = regexp.MustCompile(`(.*)\sS(\d{1,3})E(\d{1,3})$`)
	ChineseNumber      = "一|二|三|四|五|六|七|八|九|十|十一|十二|十三|十四|十五|十六|十七|十八|十九|二十"
	ChineseNumberSlice = strings.Split(ChineseNumber, "|")
	MarkRegex          = regexp.MustCompile(`[\p{P}\p{S}]`)
	SeasonTitleMatch   = regexp.MustCompile(`第\s*(\d{1,2}|` + ChineseNumber + `)\s*季`)
	MatchLanguage      = regexp.MustCompile(`(特别|普通话|粤配|中配|中文|粤语)\(版|篇\)*$`)
	MatchSpecials      = regexp.MustCompile(`(特别)篇$`)
	MatchKeyword       = regexp.MustCompile(`<em(\sclass="keyword")*>(.*?)</em>`)
	EpBlacklistRegex   = regexp.MustCompile(`PV|专访|预告|花絮|彩蛋|高光.*\d*`)
)

func InvalidEpTitle(title string) bool {
	return EpBlacklistRegex.MatchString(title)
}

func ClearTitle(title string) string {
	clearTitle := utils.StripHTMLTags(title)
	return MarkRegex.ReplaceAllLiteralString(clearTitle, "")
}

func ClearTitleAndSeason(title string) string {
	clearTitle := strings.ReplaceAll(title, " ", "")
	return SeasonTitleMatch.ReplaceAllLiteralString(ClearTitle(clearTitle), "")
}

// MatchSeason 匹配标题中的季信息 返回数字季 没匹配上则返回-1
func MatchSeason(title string) int {
	seasonMatches := SeasonTitleMatch.FindStringSubmatch(title)
	if len(seasonMatches) <= 1 {
		return -1
	}
	s, err := strconv.ParseInt(seasonMatches[1], 10, 64)
	if err == nil {
		return int(s)
	}
	return GetNumberSeasonFromChinese(seasonMatches[1])
}

func GetNumberSeasonFromChinese(chineseNumber string) int {
	for i, v := range ChineseNumberSlice {
		if v == chineseNumber {
			return i + 1
		}
	}
	return -1
}

// Match 匹配包含：季信息 标题 年份
func (p MatchParam) Match(cfg *config.DanmakuConfig, match InternalMatchParam) bool {
	title := match.Title
	if title == "" {
		return false
	}
	// 检查em标签是否有命中搜索词
	if p.CheckEm {
		emMatches := MatchKeyword.FindStringSubmatch(title)
		if len(emMatches) <= 2 || emMatches[2] == "" {
			return false
		}
		title = ClearTitle(title)
	}
	matchMode := string(p.Mode)
	// 搜索结果标题规则处理
	if r := cfg.MatchTitleRule(title, string(p.Platform)); r != nil {
		// 更改后续匹配模式
		if r.Mode != "" {
			matchMode = r.Mode
		}
		title = r.Replacement
	}

	// 优先匹配季信息
	if p.SeasonID >= 0 {
		// 如果发现 rematch 手动规则 则直接返回true
		if cfg != nil && cfg.Tokenizer.MediaRematch(string(p.Platform), match.MediaID, p.SeasonID) {
			return true
		}
		// S0
		if p.SeasonID == 0 {
			return MatchSpecials.MatchString(title)
		}
		season := MatchSeason(title)
		if season < 0 {
			if p.SeasonID != 1 {
				// 很多剧集是没有把第一季加到标题上的，如果未匹配出第一季那就继续处理
				return false
			}
		} else if season != p.SeasonID {
			return false
		}
	}
	// 匹配年份
	if !p.MatchYear(match.Year) {
		return false
	}

	// 如果是搜索模式，则匹配到命中搜索词结束
	if p.Mode == Search {
		lowerClearTitle := strings.ToLower(ClearTitleAndSeason(title))
		targetLowerTitle := strings.ToLower(ClearTitleAndSeason(p.Title))
		return strings.Contains(lowerClearTitle, targetLowerTitle)
	}
	// 语言版本处理 直接过滤掉
	// 不同平台语言标题不一致，有些会把非原版语言添加到标题，有些会把原版添加到标题（日语版）
	if !MatchLanguage.MatchString(p.Title) && MatchLanguage.MatchString(title) {
		return false
	}

	// 最后清理标题 再次匹配
	lowerClearTitle := strings.ToLower(ClearTitleAndSeason(title))
	targetLowerTitle := strings.ToLower(ClearTitleAndSeason(p.Title))
	switch matchMode {
	case Ignore:
		return true
	case Equals:
		// 使用替换方式，防止标题重复出现
		return strings.ReplaceAll(lowerClearTitle, targetLowerTitle, "") == ""
	case Contains:
		return strings.Contains(lowerClearTitle, targetLowerTitle)
	}
	return false
}

// MatchMode 用于 MatchTitle 最后的匹配方式
type MatchMode string

const (
	Equals   = "equals"
	Contains = "contains"
	Ignore   = "ignore"
	Search   = "search"
)

func (p MatchParam) MatchYear(year int) bool {
	if year <= 0 {
		return false
	}
	if p.ProductionYear <= 0 {
		return true
	}
	return year == p.ProductionYear
}

func (p MatchParam) MatchYearString(year string) (int, bool) {
	y, err := strconv.ParseInt(year, 10, 64)
	if err != nil {
		return 0, false
	}
	return int(y), p.MatchYear(int(y))
}

func (m *Media) FormatPubTime(force bool) string {
	var pubTime time.Time
	switch {
	case m.PubTime > 0:
		pubTime = time.Unix(m.PubTime, 0)
	case m.Year > 0:
		pubTime = time.Date(m.Year, 1, 1, 0, 0, 0, 0, time.UTC)
	case force:
		pubTime = time.Now()
	default:
		return ""
	}
	return pubTime.Format(time.RFC3339Nano)
}

// DandanType 将 danmaku 媒体类型转换为 dandan api 类型
func (m *Media) DandanType() {
	if m.InternalType == "" {
		return
	}
	// typeDesc则保持平台原有的
	switch m.Type {
	case Movie:
		m.Type = "movie"
	case Series:
		m.Type = "tvseries"
	default:
		m.Type = "unknown"
	}
}

// MediaType 将平台媒体类型转换为 danmaku 类型
func (m *Media) MediaType(scraper Scraper) {
	if m.InternalType == "" {
		return
	}
	if p, ok := scraper.(MediaTypeParser); ok {
		m.Type = p.Type(m.InternalType)
		m.TypeDesc = p.TypeDesc(m.InternalType)
	}
}

func (m *Manager) DeserializeDanmaku(ctx context.Context, platform, ssID, epID string) []*StandardDanmaku {
	path := filepath.Join(m.cfg.SavePath, platform, ssID, epID+"."+XMLSerializer)
	info, err := os.Stat(path)
	scrape := false
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			scrape = true
		} else {
			utils.ErrorLog(managerUtilC, err.Error())
			return nil
		}
	}
	conf := m.cfg.GetPlatformConfig(platform)
	if info != nil && conf != nil && conf.FileExpire(info.ModTime()) {
		utils.InfoLog(managerUtilC, "file expire when deserialize", "path", path)
		scrape = true
	}

	if scrape {
		if scraper := m.GetScraper(platform); scraper != nil {
			start := time.Now()
			if err = scraper.Scrape(ctx, epID); err != nil {
				utils.ErrorLog(managerUtilC, err.Error())
				return nil
			}
			utils.InfoLog(managerUtilC, "refresh success", "path", path)
			utils.DebugLog(managerUtilC, "refresh finished", "cost_ms", time.Since(start).Milliseconds())
		}
	}

	serializer := m.GetSerializer(XMLSerializer)
	if serializer == nil {
		utils.ErrorLog(managerUtilC, "xml serializer not registered")
		return nil
	}

	start := time.Now()
	data, err := serializer.Deserialize(path)
	if err != nil {
		utils.ErrorLog(managerUtilC, err.Error())
	}
	utils.DebugLog(managerUtilC, "load danmaku file finished", "cost_ms", time.Since(start).Milliseconds())
	return data
}

// NewHTTPClient creates an http.Client with a connection pool tuned for concurrent segment scraping.
func NewHTTPClient(timeout time.Duration, maxWorker int) *http.Client {
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr := base.Clone()
		tr.MaxIdleConns = 100
		tr.MaxIdleConnsPerHost = max(maxWorker*2, 16)
		tr.IdleConnTimeout = 90 * time.Second
		tr.TLSHandshakeTimeout = 10 * time.Second
		tr.ForceAttemptHTTP2 = true
		return &http.Client{
			Timeout:   timeout,
			Transport: tr,
		}
	}
	return &http.Client{Timeout: timeout}
}

func InitPlatformClient(c *PlatformClient, cfg *config.DanmakuConfig, platform Platform) bool {
	conf := cfg.GetPlatformConfig(string(platform))
	if conf == nil {
		utils.InfoLog(managerUtilC, "platform is not configured", "platform", platform)
		return false
	}
	if conf.Disabled() {
		c.Disabled = true
		utils.InfoLog(managerUtilC, "platform is disabled", "platform", platform)
		return false
	}

	c.Cookie = conf.Cookie
	c.ua = cfg.UA
	c.MaxWorker = conf.MaxWorker
	if c.MaxWorker <= 0 {
		c.MaxWorker = defaultMaxWorker
	}
	timeout := conf.Timeout
	if timeout <= 0 {
		timeout = defaultTimeoutInSeconds
	}
	c.HTTPClient = NewHTTPClient(time.Duration(timeout)*time.Second, c.MaxWorker)

	return true
}

const (
	defaultMaxWorker        = 4
	defaultTimeoutInSeconds = 30
)
