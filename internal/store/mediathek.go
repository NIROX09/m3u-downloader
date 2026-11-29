package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrInvalidContentType = errors.New("content type must be movie, series_episode, or unknown")
var ErrInvalidMediathekMapping = errors.New("invalid Mediathek content mapping")
var ErrInvalidMediathekSubscription = errors.New("invalid Mediathek subscription")
var ErrMediathekSubscriptionExists = errors.New("Mediathek subscription already exists")

type MediathekItemRow struct {
	ID            int64  `json:"id"`
	ExternalKey   string `json:"external_key"`
	ContentType   string `json:"content_type"`
	Channel       string `json:"channel"`
	Topic         string `json:"topic"`
	Title         string `json:"title"`
	EpisodeTitle  string `json:"episode_title,omitempty"`
	PartNumber    int    `json:"part_number,omitempty"`
	Description   string `json:"description"`
	SeriesTitle   string `json:"series_title"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	Special       bool   `json:"special,omitempty"`
	Timestamp     int64  `json:"timestamp"`
	Duration      int64  `json:"duration"`
	Size          int64  `json:"size"`
	VideoHDURL    string `json:"url_video_hd"`
	VideoURL      string `json:"url_video"`
	VideoLowURL   string `json:"url_video_low"`
	WebsiteURL    string `json:"url_website"`
	SubtitleURL   string `json:"url_subtitle"`
	JobStatus     string `json:"job_status,omitempty"`
	RawMetadata   string `json:"-"`
	FirstSeenAt   int64  `json:"first_seen_at"`
	LastSeenAt    int64  `json:"last_seen_at"`
}

type MediathekSubscriptionFilter struct {
	SeriesTitle string `json:"series_title"`
	Channel     string `json:"channel"`
	Topic       string `json:"topic"`
}

type MediathekSubscriptionRow struct {
	ID           int64  `json:"id"`
	Title        string `json:"title"`
	Channel      string `json:"channel"`
	Topic        string `json:"topic"`
	Active       bool   `json:"active"`
	CreatedAt    int64  `json:"created_at"`
	LastSyncedAt *int64 `json:"last_synced_at"`
	SearchJSON   string `json:"-"`
}

func (s *Store) CreateMediathekSubscription(
	ctx context.Context,
	filter MediathekSubscriptionFilter,
) (int64, error) {
	filter.SeriesTitle = strings.TrimSpace(filter.SeriesTitle)
	filter.Channel = strings.TrimSpace(filter.Channel)
	filter.Topic = strings.TrimSpace(filter.Topic)
	if filter.SeriesTitle == "" || filter.Channel == "" || filter.Topic == "" {
		return 0, fmt.Errorf("%w: series title, channel, and topic are required",
			ErrInvalidMediathekSubscription)
	}
	searchJSON, err := json.Marshal(filter)
	if err != nil {
		return 0, fmt.Errorf("encode Mediathek subscription: %w", err)
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO mediathek_subscriptions(search_json,title,active,created_at)
		VALUES(?,?,1,?)`, string(searchJSON), filter.SeriesTitle, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return 0, ErrMediathekSubscriptionExists
		}
		return 0, err
	}
	return result.LastInsertId()
}

func (s *Store) ListMediathekSubscriptions(ctx context.Context) ([]MediathekSubscriptionRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,search_json,title,active,created_at,last_synced_at
		FROM mediathek_subscriptions
		ORDER BY title COLLATE NOCASE,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var subscriptions []MediathekSubscriptionRow
	for rows.Next() {
		var subscription MediathekSubscriptionRow
		var active int
		var lastSynced sql.NullInt64
		if err := rows.Scan(
			&subscription.ID, &subscription.SearchJSON, &subscription.Title,
			&active, &subscription.CreatedAt, &lastSynced,
		); err != nil {
			return nil, err
		}
		var filter MediathekSubscriptionFilter
		if err := json.Unmarshal([]byte(subscription.SearchJSON), &filter); err != nil {
			return nil, fmt.Errorf("decode Mediathek subscription %d: %w", subscription.ID, err)
		}
		subscription.Channel = filter.Channel
		subscription.Topic = filter.Topic
		subscription.Active = active != 0
		if lastSynced.Valid {
			value := lastSynced.Int64
			subscription.LastSyncedAt = &value
		}
		subscriptions = append(subscriptions, subscription)
	}
	return subscriptions, rows.Err()
}

func (s *Store) DeleteMediathekSubscription(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM mediathek_subscriptions WHERE id=?`, id)
	if err != nil {
		return err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if deleted == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) MarkMediathekSubscriptionSynced(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx,
		`UPDATE mediathek_subscriptions SET last_synced_at=? WHERE id=? AND active=1`,
		time.Now().Unix(), id)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) UpsertMediathekItems(ctx context.Context, items []MediathekItemRow) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO mediathek_items(
			external_key,content_type,channel,topic,title,description,timestamp,duration,size,
			url_video_hd,url_video,url_video_low,url_website,url_subtitle,raw_metadata,first_seen_at,last_seen_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(external_key) DO UPDATE SET
			channel=excluded.channel,
			topic=excluded.topic,
			title=excluded.title,
			description=excluded.description,
			timestamp=excluded.timestamp,
			duration=excluded.duration,
			size=excluded.size,
			url_video_hd=excluded.url_video_hd,
			url_video=excluded.url_video,
			url_video_low=excluded.url_video_low,
			url_website=excluded.url_website,
			url_subtitle=excluded.url_subtitle,
			raw_metadata=excluded.raw_metadata,
			last_seen_at=excluded.last_seen_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().Unix()
	for _, item := range items {
		if strings.TrimSpace(item.ExternalKey) == "" || strings.TrimSpace(item.Title) == "" {
			return errors.New("Mediathek item external key and title are required")
		}
		if !validContentType(item.ContentType) {
			return ErrInvalidContentType
		}
		firstSeen := item.FirstSeenAt
		if firstSeen == 0 {
			firstSeen = now
		}
		lastSeen := item.LastSeenAt
		if lastSeen == 0 {
			lastSeen = now
		}
		if _, err := stmt.ExecContext(ctx,
			item.ExternalKey, item.ContentType, item.Channel, item.Topic, item.Title, item.Description,
			nullableInt64(item.Timestamp), nullableInt64(item.Duration), nullableInt64(item.Size),
			item.VideoHDURL, item.VideoURL, item.VideoLowURL, item.WebsiteURL, item.SubtitleURL,
			item.RawMetadata, firstSeen, lastSeen,
		); err != nil {
			return fmt.Errorf("upsert Mediathek item %q: %w", item.ExternalKey, err)
		}
	}
	return tx.Commit()
}

func validContentType(contentType string) bool {
	return contentType == "movie" || contentType == "series_episode" || contentType == "unknown"
}

func nullableInt64(value int64) any {
	if value == 0 {
		return nil
	}
	return value
}

func (s *Store) GetMediathekItem(ctx context.Context, id int64) (*MediathekItemRow, error) {
	item, err := scanMediathekItem(s.db.QueryRowContext(ctx, `
		SELECT id,external_key,content_type,channel,topic,title,description,series_title,
		       COALESCE(season_number,0),COALESCE(episode_number,0),
		       COALESCE(timestamp,0),COALESCE(duration,0),COALESCE(size,0),
		       url_video_hd,url_video,url_video_low,url_website,url_subtitle,raw_metadata,
		       first_seen_at,last_seen_at
		FROM mediathek_items WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Store) GetMediathekItemByExternalKey(ctx context.Context, key string) (*MediathekItemRow, error) {
	item, err := scanMediathekItem(s.db.QueryRowContext(ctx, `
		SELECT id,external_key,content_type,channel,topic,title,description,series_title,
		       COALESCE(season_number,0),COALESCE(episode_number,0),
		       COALESCE(timestamp,0),COALESCE(duration,0),COALESCE(size,0),
		       url_video_hd,url_video,url_video_low,url_website,url_subtitle,raw_metadata,
		       first_seen_at,last_seen_at
		FROM mediathek_items WHERE external_key=?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Store) ListMediathekItems(ctx context.Context, search, contentType string, limit, offset int) ([]MediathekItemRow, int, error) {
	if !validContentType(contentType) && contentType != "" {
		return nil, 0, ErrInvalidContentType
	}
	if limit < 1 || limit > 100 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	search = "%" + strings.TrimSpace(search) + "%"

	var total int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM mediathek_items
		WHERE (?='' OR content_type=?)
		  AND (?='%%' OR title LIKE ? COLLATE NOCASE OR channel LIKE ? COLLATE NOCASE
		       OR topic LIKE ? COLLATE NOCASE OR description LIKE ? COLLATE NOCASE)`,
		contentType, contentType, search, search, search, search, search).Scan(&total)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,external_key,content_type,channel,topic,title,description,series_title,
		       COALESCE(season_number,0),COALESCE(episode_number,0),
		       COALESCE(timestamp,0),COALESCE(duration,0),COALESCE(size,0),
		       url_video_hd,url_video,url_video_low,url_website,url_subtitle,raw_metadata,
		       first_seen_at,last_seen_at
		FROM mediathek_items
		WHERE (?='' OR content_type=?)
		  AND (?='%%' OR title LIKE ? COLLATE NOCASE OR channel LIKE ? COLLATE NOCASE
		       OR topic LIKE ? COLLATE NOCASE OR description LIKE ? COLLATE NOCASE)
		ORDER BY COALESCE(timestamp,0) DESC, title COLLATE NOCASE, id
		LIMIT ? OFFSET ?`,
		contentType, contentType, search, search, search, search, search, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []MediathekItemRow
	for rows.Next() {
		item, err := scanMediathekItem(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (s *Store) ListMediathekSeriesItems(ctx context.Context, topic, channel string) ([]MediathekItemRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,external_key,content_type,channel,topic,title,description,series_title,
		       COALESCE(season_number,0),COALESCE(episode_number,0),
		       COALESCE(timestamp,0),COALESCE(duration,0),COALESCE(size,0),
		       url_video_hd,url_video,url_video_low,url_website,url_subtitle,raw_metadata,
		       first_seen_at,last_seen_at
		FROM mediathek_items
		WHERE topic=? COLLATE NOCASE AND channel=? COLLATE NOCASE
		ORDER BY COALESCE(season_number,0),COALESCE(episode_number,0),
		         COALESCE(timestamp,0),title COLLATE NOCASE,id`,
		strings.TrimSpace(topic), strings.TrimSpace(channel))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []MediathekItemRow
	for rows.Next() {
		item, err := scanMediathekItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func scanMediathekItem(row interface{ Scan(...any) error }) (MediathekItemRow, error) {
	var item MediathekItemRow
	err := row.Scan(
		&item.ID, &item.ExternalKey, &item.ContentType, &item.Channel, &item.Topic, &item.Title,
		&item.Description, &item.SeriesTitle, &item.SeasonNumber, &item.EpisodeNumber,
		&item.Timestamp, &item.Duration, &item.Size, &item.VideoHDURL,
		&item.VideoURL, &item.VideoLowURL, &item.WebsiteURL, &item.SubtitleURL, &item.RawMetadata,
		&item.FirstSeenAt, &item.LastSeenAt,
	)
	return item, err
}

func (s *Store) SetMediathekContentType(ctx context.Context, id int64, contentType string) error {
	return s.SetMediathekMapping(ctx, id, contentType, "", nil, nil)
}

func (s *Store) SetMediathekMapping(ctx context.Context, id int64, contentType, seriesTitle string, season, episode *int) error {
	if !validContentType(contentType) {
		return ErrInvalidContentType
	}
	seriesTitle = strings.TrimSpace(seriesTitle)
	if contentType == "series_episode" {
		if seriesTitle == "" {
			return fmt.Errorf("%w: series title is required for an episode", ErrInvalidMediathekMapping)
		}
		if (season == nil) != (episode == nil) ||
			(season != nil && (*season < 0 || *episode < 1)) {
			return fmt.Errorf("%w: season and episode must be provided together with a non-negative season and positive episode", ErrInvalidMediathekMapping)
		}
	} else {
		seriesTitle, season, episode = "", nil, nil
	}
	var seasonValue, episodeValue any
	if season != nil {
		seasonValue = *season
		episodeValue = *episode
	}
	result, err := s.db.ExecContext(ctx,
		`UPDATE mediathek_items
		 SET content_type=?,series_title=?,season_number=?,episode_number=?
		 WHERE id=?`,
		contentType, seriesTitle, seasonValue, episodeValue, id)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) EnqueueMediathekItem(ctx context.Context, itemID int64, destPath string) (int64, error) {
	item, err := s.GetMediathekItem(ctx, itemID)
	if err != nil {
		return 0, err
	}
	if item == nil {
		return 0, sql.ErrNoRows
	}
	if item.ContentType == "unknown" {
		return 0, ErrInvalidContentType
	}
	kind := "vod"
	if item.ContentType == "series_episode" {
		if strings.TrimSpace(item.SeriesTitle) == "" {
			return 0, fmt.Errorf("%w: series title is required before queueing this episode", ErrInvalidMediathekMapping)
		}
		kind = "episode"
	}
	return s.EnqueueSourceJob(ctx, SourceMediathek, kind, int(item.ID), item.ContentType, destPath)
}

func (s *Store) RequestMediathekRedownload(ctx context.Context, itemID int64, destPath string) (int64, error) {
	item, err := s.GetMediathekItem(ctx, itemID)
	if err != nil {
		return 0, err
	}
	if item == nil {
		return 0, sql.ErrNoRows
	}
	if item.ContentType == "unknown" {
		return 0, ErrInvalidContentType
	}
	if strings.TrimSpace(destPath) == "" {
		return 0, ErrInvalidJob
	}
	kind := "vod"
	if item.ContentType == "series_episode" {
		if strings.TrimSpace(item.SeriesTitle) == "" {
			return 0, fmt.Errorf("%w: series title is required before queueing this episode", ErrInvalidMediathekMapping)
		}
		kind = "episode"
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs(source,kind,source_id,content_type,status,dest_path,created_at,phase)
		VALUES(?,?,?,?, 'pending', ?, ?, 'awaiting_confirmation')`,
		SourceMediathek, kind, itemID, item.ContentType, destPath, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return 0, ErrAlreadyQueued
		}
		return 0, err
	}
	return result.LastInsertId()
}
