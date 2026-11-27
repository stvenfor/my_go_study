// service.go 音乐域 —— 曲目列表与正在播放。
package music

import (
	"context"
	"errors"
)

// ErrTrackNotFound 曲目不存在。
var ErrTrackNotFound = errors.New("曲目不存在")

// Track 曲目。cover_url / audio_url 为空时客户端应显示占位而不是假封面。
type Track struct {
	ID              string `json:"id" gorm:"column:track_id;primaryKey"`
	Title           string `json:"title" gorm:"column:title"`
	Artist          string `json:"artist" gorm:"column:artist"`
	Album           string `json:"album" gorm:"column:album"`
	CoverURL        string `json:"cover_url" gorm:"column:cover_url"`
	AudioURL        string `json:"audio_url" gorm:"column:audio_url"`
	DurationSeconds int    `json:"duration_seconds" gorm:"column:duration_seconds"`
	Sort            int    `json:"-" gorm:"column:sort"`
}

// TableName GORM 表名。
func (Track) TableName() string { return "wys_music_tracks" }

// Repository 音乐曲目仓储。
type Repository interface {
	ListTracks(ctx context.Context) ([]Track, error)
	GetTrack(ctx context.Context, trackID string) (*Track, error)
	FirstTrack(ctx context.Context) (*Track, error)
}

// Service 音乐域。
type Service struct {
	repo Repository
}

func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

// List GET /api/v1/music/tracks。
func (s *Service) List(ctx context.Context) ([]Track, error) {
	tracks, err := s.repo.ListTracks(ctx)
	if err != nil {
		return nil, err
	}
	if tracks == nil {
		tracks = []Track{}
	}
	return tracks, nil
}

// NowPlaying GET /api/v1/music/now-playing：trackID 为空时返回列表首曲。
func (s *Service) NowPlaying(ctx context.Context, trackID string) (*Track, error) {
	if trackID != "" {
		return s.repo.GetTrack(ctx, trackID)
	}
	return s.repo.FirstTrack(ctx)
}
