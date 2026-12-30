package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/go-co-op/gocron/v2"

	"danmaku-tool/internal/api/dandan"
	"danmaku-tool/internal/config"
	"danmaku-tool/internal/danmaku"
	_ "danmaku-tool/internal/metadata"
	_ "danmaku-tool/internal/platform"
	"danmaku-tool/internal/service"
	"danmaku-tool/internal/utils"
)

const appC = "app"

// App manages the explicit wiring and lifecycle of core backend components.
type App struct {
	Config    *config.DanmakuConfig
	Manager   *danmaku.Manager
	Converter *service.Converter
	Source    service.DandanSourceMode
	Cache     *dandan.DanmakuCache
	Handler   *dandan.Handler

	scheduler gocron.Scheduler
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
}

// NewCLI initializes an App instance for CLI scraping commands.
func NewCLI(ctx context.Context, configPath string) (*App, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	utils.InitLogger(cfg.Debug, false)

	manager := danmaku.NewManager(cfg)
	manager.InitPlatforms(ctx)

	return &App{
		Config:  cfg,
		Manager: manager,
	}, nil
}

// NewServer initializes an App instance for the DanDanPlay HTTP server.
func NewServer(ctx context.Context, configPath string) (*App, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	utils.InitLogger(cfg.Debug, true)

	manager := danmaku.NewManager(cfg)
	manager.InitPlatforms(ctx)
	manager.InitMetadata()

	conv := service.NewConverter()

	source, err := service.NewDandanSource(cfg, manager, conv)
	if err != nil {
		utils.ErrorLog(appC, err.Error())
	}

	cache, err := dandan.NewDanmakuCache(&cfg.DanDan)
	if err != nil {
		return nil, err
	}

	scheduler, err := gocron.NewScheduler()
	if err != nil {
		_ = cache.Close()
		return nil, err
	}
	for _, j := range manager.Jobs() {
		if jobErr := j.CreateJob(scheduler); jobErr != nil {
			utils.ErrorLog(appC, jobErr.Error())
		}
	}
	scheduler.Start()

	bgCtx, bgCancel := context.WithCancel(ctx)
	a := &App{
		Config:    cfg,
		Manager:   manager,
		Converter: conv,
		Source:    source,
		Cache:     cache,
		Handler:   dandan.NewHandler(cfg, source, cache),
		scheduler: scheduler,
		bgCancel:  bgCancel,
	}

	// Tracked async OpenCC dictionary initialization
	a.bgWG.Go(func() {
		if err := conv.Init(); err != nil {
			utils.ErrorLog(appC, "opencc init failed", "error", err)
		}
	})

	// Tracked async connectivity checks (e.g. Emby)
	for _, pinger := range manager.Pingers() {
		p := pinger
		a.bgWG.Go(func() {
			pingCtx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
			defer cancel()
			if err := p.Ping(pingCtx); err != nil {
				utils.ErrorLog(appC, err.Error())
			}
		})
	}

	return a, nil
}

// Close gracefully stops background tasks, scheduler, persistence, and cache.
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	if a.bgCancel != nil {
		a.bgCancel()
	}

	var errs []error
	if a.scheduler != nil {
		if err := a.scheduler.Shutdown(); err != nil {
			errs = append(errs, err)
		}
	}

	a.bgWG.Wait()

	if a.Source != nil {
		if err := a.Source.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if a.Cache != nil {
		if err := a.Cache.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
