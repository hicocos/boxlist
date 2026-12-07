package db

import (
	"context"
	"slices"

	"github.com/OpenListTeam/OpenList/v4/internal/audiotags"
	"gorm.io/gorm/clause"
)

type AudioMetadata struct {
	Key                string `gorm:"primaryKey;size:64"`
	audiotags.Metadata `gorm:"embedded"`
}

func GetAudioMetadata(ctx context.Context, keys []string) (map[string]audiotags.Metadata, error) {
	result := make(map[string]audiotags.Metadata)
	for batch := range slices.Chunk(keys, 500) {
		var entries []AudioMetadata
		if err := db.WithContext(ctx).Where(clause.IN{Column: "key", Values: asValues(batch)}).Find(&entries).Error; err != nil {
			return nil, err
		}
		for _, entry := range entries {
			result[entry.Key] = entry.Metadata
		}
	}
	return result, nil
}

func asValues(keys []string) []any {
	values := make([]any, len(keys))
	for i, key := range keys {
		values[i] = key
	}
	return values
}

func SaveAudioMetadata(ctx context.Context, key string, tags audiotags.Metadata) error {
	entry := AudioMetadata{Key: key, Metadata: tags}
	return db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
}
