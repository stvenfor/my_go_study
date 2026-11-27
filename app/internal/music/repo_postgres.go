// repo_postgres.go 音乐域 Postgres 仓储、建表兜底与种子。
package music

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PostgresRepository 音乐曲目 Postgres。
type PostgresRepository struct {
	db *gorm.DB
}

func NewPostgresRepository(db *gorm.DB) *PostgresRepository {
	return &PostgresRepository{db: db}
}

// EnsureSchema 幂等建表兜底（权威 DDL 见 migrations/）。
func EnsureSchema(db *gorm.DB) error {
	if db == nil {
		return errors.New("db nil")
	}
	return db.AutoMigrate(&Track{})
}

func (r *PostgresRepository) ListTracks(ctx context.Context) ([]Track, error) {
	var rows []Track
	err := r.db.WithContext(ctx).Order("sort ASC, track_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) GetTrack(ctx context.Context, trackID string) (*Track, error) {
	var row Track
	err := r.db.WithContext(ctx).Where("track_id = ?", trackID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTrackNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *PostgresRepository) FirstTrack(ctx context.Context) (*Track, error) {
	var row Track
	err := r.db.WithContext(ctx).Order("sort ASC, track_id ASC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTrackNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// EnsureSeed 写入演示曲目（幂等）。
func EnsureSeed(db *gorm.DB) error {
	if db == nil {
		return errors.New("db nil")
	}
	const sampleAudio = "https://www.soundhelix.com/examples/mp3/SoundHelix-Song-1.mp3"
	tracks := []Track{
		{ID: "ya-ali", Title: "Ya Ali", Artist: "DJMaza", Album: "DJMaza 精选", CoverURL: "https://picsum.photos/seed/music1/300/300", AudioURL: sampleAudio, DurationSeconds: 214, Sort: 1},
		{ID: "ek-do-teen", Title: "Ek Do Teen", Artist: "DJMaza", Album: "DJMaza 精选", CoverURL: "https://picsum.photos/seed/music2/300/300", AudioURL: sampleAudio, DurationSeconds: 236, Sort: 2},
		{ID: "16-yeh-dil", Title: "16 yeh dil diwana hai", Artist: "Classic", Album: "经典回顾", CoverURL: "https://picsum.photos/seed/music3/300/300", AudioURL: sampleAudio, DurationSeconds: 248, Sort: 3},
		{ID: "shape-of-you", Title: "Shape of You", Artist: "Ed Sheeran", Album: "÷", CoverURL: "https://picsum.photos/seed/music4/300/300", AudioURL: sampleAudio, DurationSeconds: 233, Sort: 4},
		{ID: "blinding-lights", Title: "Blinding Lights", Artist: "The Weeknd", Album: "After Hours", CoverURL: "https://picsum.photos/seed/music5/300/300", AudioURL: sampleAudio, DurationSeconds: 200, Sort: 5},
		{ID: "levitating", Title: "Levitating", Artist: "Dua Lipa", Album: "Future Nostalgia", CoverURL: "https://picsum.photos/seed/music6/300/300", AudioURL: sampleAudio, DurationSeconds: 203, Sort: 6},
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&tracks).Error
}
