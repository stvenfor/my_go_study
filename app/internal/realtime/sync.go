package realtime

import (
	"context"

	"common/config"
	"model/entity"
	"model/repository"
)

// SyncInput 增量同步请求。
type SyncInput struct {
	UserID   string
	SinceSeq int64
	Topics   []string
}

// SyncOutput 增量同步响应。
type SyncOutput struct {
	Events    []entity.RealtimeEnvelope
	LatestSeq int64
}

// SyncUsecase 重连 sync 用例。
type SyncUsecase struct {
	events repository.RealtimeEventRepository
	cfg    config.Config
}

// NewSyncUsecase 创建 sync 用例。
func NewSyncUsecase(events repository.RealtimeEventRepository, cfg config.Config) *SyncUsecase {
	return &SyncUsecase{events: events, cfg: cfg}
}

// Sync 按 seq 补发事件。
func (u *SyncUsecase) Sync(ctx context.Context, input SyncInput) (*SyncOutput, error) {
	events, latestSeq, err := u.events.ListSince(
		ctx,
		input.UserID,
		input.SinceSeq,
		input.Topics,
		u.cfg.Realtime.EventRetention,
	)
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []entity.RealtimeEnvelope{}
	}
	return &SyncOutput{
		Events:    events,
		LatestSeq: latestSeq,
	}, nil
}
