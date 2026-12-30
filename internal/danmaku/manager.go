package danmaku

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"sync"

	"github.com/go-co-op/gocron/v2"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/utils"
)

type MediaType string

const (
	Series = "series" // 季
	Movie  = "movie"  // 单集
)

type Media struct {
	Type         MediaType
	InternalType string // 平台内部 媒体类型 使用该类型来转换到应用内类型 和 dandan api类型
	TypeDesc     string // 类型描述 TV动画 / 综艺
	ID           string // 存储平台实际id
	Title        string
	Desc         string
	Cover        string
	Year         int
	PubTime      int64 // unix seconds
	EpisodeCount int
	Episodes     []*MediaEpisode
	Platform     Platform
}

type MediaEpisode struct {
	ID        string // 存储平台实际的id
	EpisodeID string // 第几话
	Title     string

	SeasonID int
}

type PlatformClient struct {
	MaxWorker  int
	Cookie     string
	HTTPClient *http.Client
	Disabled   bool
	ua         string
}

type Scraper interface {
	// Scrape 抓取并保存弹幕 各个平台视频id/剧集id 看各自实现
	Scrape(ctx context.Context, id string) error
	// GetDanmaku 实时获取平台弹幕 id是各自平台的视频id
	GetDanmaku(ctx context.Context, id string) ([]*StandardDanmaku, error)
	Media(ctx context.Context, id string) (*Media, error)
	// Match 匹配剧集信息，如果是剧集，会获取ep信息同时返回
	Match(ctx context.Context, param MatchParam) ([]*Media, error)
	// CheckEm 是否检查搜索结果em标签
	CheckEm() bool
	Platform() Platform
}

type MediaTypeParser interface {
	// Type 将平台内部媒体类型转换为 danmaku 类型
	Type(internalType string) MediaType
	// TypeDesc 平台内部类型名称
	TypeDesc(internalType string) string
}

type MediaIDParser interface {
	// ParseNumber 将字符串id转换成数字id，<=0 则失败
	ParseNumber(id string) int64
}

type MetadataService interface {
	Source() Source
	// Episodes 获取所有ep
	Episodes(ctx context.Context, id string) ([]*MediaEpisode, error)
	// Year 搜索获取媒体年份 如果传入了季id则获取对应季的年份 季节只有多余1季的才获取季节年份
	// 默认只返回第一个搜索结果的年份
	Year(ctx context.Context, name, seasonID string) (int, error)
}

// Pinger can be implemented by metadata services or scrapers to support async connectivity checks.
type Pinger interface {
	Ping(ctx context.Context) error
}

type Job interface {
	CreateJob(scheduler gocron.Scheduler) error
}

type SerializerData struct {
	Platform            Platform
	FullPath, Filename  string
	Data                []*StandardDanmaku
	DurationInMills     int64
	SeasonID, EpisodeID string
	// ass 文件用
	ResX, ResY int // 视频分辨率
}

type DataSerializer interface {
	Serialize(data *SerializerData) error
	Deserialize(file string) ([]*StandardDanmaku, error)
	Type() string
}

const (
	XMLSerializer = "xml"
	ASSSerializer = "ass"
)

// https://api.dandanplay.net/swagger/index.html#/%E5%BC%B9%E5%B9%95/Comment_GetComment
// p 出现时间,模式,颜色,用户ID

type StandardDanmaku struct {
	OffsetMills int64 // 偏移量 ms 注意dandan中保存的是秒，保留2位小数，这里为了精度使用ms，在API返回或者写入时才进行转换
	Mode        int   // 1普通 4底部 5顶部
	Color       int   // 颜色 数字格式 16777215
	// 以上三个字段按照顺序兼容dandan API p字段

	Content string // dandan API m字段

	// 以下字段用于其他记录
	FontSize int32 // 字体大小
	Platform Platform
}

type MatchParam struct {
	// 视频时长
	DurationSeconds int64
	// 季 集 数字id，默认为-1，代表无季集信息
	SeasonID, EpisodeID int
	// 电影或者剧集数字年份
	ProductionYear int
	// 用于搜索的标题 用于直接搜索无需再次处理
	Title string
	// 匹配模式 MatchMode
	Mode MatchMode
	// 平台
	Platform Platform
	// 是否检查em标签 腾讯和b站返回结果带em标签用于判断是否命中
	CheckEm bool
}

type InternalMatchParam struct {
	MediaID string
	Title   string
	Year    int
}

const (
	WhiteColor = 16777215
	NormalMode = 1
	BottomMode = 4
	TopMode    = 5
)

type Platform string

const (
	Bilibili Platform = "bilibili"
	Tencent  Platform = "tencent"
	Youku    Platform = "youku"
	Iqiyi    Platform = "iqiyi"
)

type Source string

const (
	Emby Source = "emby"
)

// PlatformFactory creates a platform Scraper instance for a Manager.
// Returning (nil, nil) indicates the platform is unconfigured or disabled.
type PlatformFactory func(ctx context.Context, m *Manager) (Scraper, error)

// MetadataFactory creates a MetadataService instance for a Manager.
// Returning (nil, nil) indicates the metadata provider is unconfigured.
type MetadataFactory func(cfg *config.DanmakuConfig) (MetadataService, error)

var (
	factoryMu         sync.RWMutex
	platformFactories = make(map[Platform]PlatformFactory)
	platformOrder     []Platform
	metadataFactories = make(map[Source]MetadataFactory)
	metadataOrder     []Source
)

// RegisterPlatformFactory registers a platform plugin factory (called from platform init()).
func RegisterPlatformFactory(platform Platform, factory PlatformFactory) {
	factoryMu.Lock()
	defer factoryMu.Unlock()
	if _, exists := platformFactories[platform]; !exists {
		platformOrder = append(platformOrder, platform)
	}
	platformFactories[platform] = factory
}

// RegisterMetadataFactory registers a metadata plugin factory (called from metadata init()).
func RegisterMetadataFactory(source Source, factory MetadataFactory) {
	factoryMu.Lock()
	defer factoryMu.Unlock()
	if _, exists := metadataFactories[source]; !exists {
		metadataOrder = append(metadataOrder, source)
	}
	metadataFactories[source] = factory
}

// Platforms returns all registered platform names.
func Platforms() []string {
	factoryMu.RLock()
	defer factoryMu.RUnlock()
	res := make([]string, 0, len(platformOrder))
	for _, p := range platformOrder {
		res = append(res, string(p))
	}
	return res
}

// ValidPlatform reports whether a platform plugin is registered.
func ValidPlatform(platform string) bool {
	factoryMu.RLock()
	defer factoryMu.RUnlock()
	_, ok := platformFactories[Platform(platform)]
	return ok
}

// Manager holds isolated, thread-safe runtime instances of scrapers, metadata providers,
// serializers, and scheduled jobs for a single application instance.
type Manager struct {
	mu           sync.RWMutex
	cfg          *config.DanmakuConfig
	scrapers     map[Platform]Scraper
	scraperList  []Scraper
	metadata     map[Source]MetadataService
	metadataList []MetadataService
	serializers  map[string]DataSerializer
	jobs         []Job
	pingers      []Pinger
}

// NewManager creates a Manager pre-populated with default XML and ASS serializers.
func NewManager(cfg *config.DanmakuConfig) *Manager {
	m := &Manager{
		cfg:         cfg,
		scrapers:    make(map[Platform]Scraper),
		metadata:    make(map[Source]MetadataService),
		serializers: make(map[string]DataSerializer, 2),
	}
	m.RegisterSerializer(&DataXMLPersist{Indent: true})
	m.RegisterSerializer(&DataAssPersist{})
	return m
}

func (m *Manager) Config() *config.DanmakuConfig {
	return m.cfg
}

// InitPlatforms instantiates all registered platform factories.
// Failures for individual platforms are logged so other platforms continue working.
func (m *Manager) InitPlatforms(ctx context.Context) {
	factoryMu.RLock()
	order := slices.Clone(platformOrder)
	factories := maps.Clone(platformFactories)
	factoryMu.RUnlock()

	for _, p := range order {
		s, err := factories[p](ctx, m)
		if err != nil {
			utils.ErrorLog("manager", err.Error(), "platform", p)
			continue
		}
		if s != nil {
			m.RegisterScraper(s)
		}
	}
}

// InitMetadata instantiates all registered metadata factories synchronously.
func (m *Manager) InitMetadata() {
	factoryMu.RLock()
	order := slices.Clone(metadataOrder)
	factories := maps.Clone(metadataFactories)
	factoryMu.RUnlock()

	for _, src := range order {
		meta, err := factories[src](m.cfg)
		if err != nil {
			utils.ErrorLog("manager", err.Error(), "source", src)
			continue
		}
		if meta != nil {
			m.RegisterMetadata(meta)
		}
	}
}

func (m *Manager) RegisterScraper(scraper Scraper) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := scraper.Platform()
	if _, exists := m.scrapers[p]; !exists {
		m.scraperList = append(m.scraperList, scraper)
	}
	m.scrapers[p] = scraper
	if j, ok := scraper.(Job); ok {
		m.jobs = append(m.jobs, j)
	}
	if pinger, ok := scraper.(Pinger); ok {
		m.pingers = append(m.pingers, pinger)
	}
}

func (m *Manager) RegisterMetadata(meta MetadataService) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := meta.Source()
	if _, exists := m.metadata[s]; !exists {
		m.metadataList = append(m.metadataList, meta)
	}
	m.metadata[s] = meta
	if pinger, ok := meta.(Pinger); ok {
		m.pingers = append(m.pingers, pinger)
	}
}

func (m *Manager) RegisterSerializer(serializer DataSerializer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.serializers[serializer.Type()] = serializer
}

func (m *Manager) GetScraper(platform string) Scraper {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.scrapers[Platform(platform)]
}

func (m *Manager) GetMetadata(src string) MetadataService {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.metadata[Source(src)]
}

func (m *Manager) Scrapers() []Scraper {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.scraperList)
}

func (m *Manager) MetadataServices() []MetadataService {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.metadataList)
}

func (m *Manager) Jobs() []Job {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.jobs)
}

func (m *Manager) Pingers() []Pinger {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.pingers)
}

func (m *Manager) GetSerializer(typ string) DataSerializer {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.serializers[typ]
}
