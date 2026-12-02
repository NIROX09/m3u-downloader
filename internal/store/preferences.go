package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
)

const (
	tempCleanupRetentionKey = "temp_cleanup_retention_hours"
	discReadingPausedKey    = "disc_reading_paused"
)

func (s *Store) GetDiscReadingPaused(ctx context.Context) (bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx,
		`SELECT value FROM app_preferences WHERE key=?`, discReadingPausedKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	paused, err := strconv.ParseBool(raw)
	if err != nil {
		return false, err
	}
	return paused, nil
}

func (s *Store) SetDiscReadingPaused(ctx context.Context, paused bool) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO app_preferences(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		discReadingPausedKey, strconv.FormatBool(paused))
	return err
}

func (s *Store) GetTempCleanupRetentionHours(ctx context.Context) (int, error) {
	var raw string
	err := s.db.QueryRowContext(ctx,
		`SELECT value FROM app_preferences WHERE key=?`, tempCleanupRetentionKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, err
	}
	return value, nil
}

func (s *Store) SetTempCleanupRetentionHours(ctx context.Context, hours int) error {
	if hours < 0 || hours > 87600 {
		return errors.New("retention hours must be between 0 and 87600")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO app_preferences(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		tempCleanupRetentionKey, strconv.Itoa(hours))
	return err
}
