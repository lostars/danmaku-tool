package service

import (
	"context"

	"danmaku-tool/internal/config"
	"danmaku-tool/internal/danmaku"
	"danmaku-tool/internal/utils"
	"danmaku-tool/internal/web"
)

const fileTimeDataC = "file_time_data"

type FileService struct {
	*RealTimeService
}

func NewFileService(cfg *config.DanmakuConfig, manager *danmaku.Manager, conv *Converter) (*FileService, error) {
	base, err := NewRealTimeService(cfg, manager, conv)
	if err != nil {
		return nil, err
	}
	fs := &FileService{RealTimeService: base}
	utils.InfoLog(fileTimeDataC, "mode enabled", "mode", fs.Mode())
	return fs, nil
}

func (c *FileService) GetDanmaku(ctx context.Context, param CommentParam) (*CommentResult, error) {
	platform, ssID, epID, found := c.decodeGlobalID(param.ID)
	if !found {
		return nil, web.ErrBadRequestOf("invalid param")
	}

	// load from file
	data := c.manager.DeserializeDanmaku(ctx, platform, ssID, epID)
	return buildCommentResult(data, c.converter, param.Convert), nil
}

func (c *FileService) Mode() Mode {
	return ModeFile
}
