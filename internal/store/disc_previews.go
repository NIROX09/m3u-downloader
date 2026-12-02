package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrDiscTitlePreviewExists = errors.New("disc title preview already exists")
var ErrDiscTitlePreviewNotSelectable = errors.New("disc title preview is not awaiting a selection")
var ErrInvalidDiscTitleSelection = errors.New("invalid disc title selection")

type DiscTitlePreviewRow struct {
	DiscKey         string `json:"disc_key"`
	DriveID         string `json:"drive_id"`
	VolumeName      string `json:"volume_name"`
	MediaType       string `json:"media_type"`
	TitlesJSON      string `json:"titles_json"`
	RecognitionJSON string `json:"recognition_json"`
	SelectedJSON    string `json:"selected_json"`
	MetadataOnly    bool   `json:"metadata_only"`
	Status          string `json:"status"`
	LastError       string `json:"last_error"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

func (s *Store) GetDiscTitlePreview(ctx context.Context, discKey string) (DiscTitlePreviewRow, error) {
	var row DiscTitlePreviewRow
	err := s.db.QueryRowContext(ctx, `
		SELECT disc_key,drive_id,volume_name,media_type,titles_json,recognition_json,
		       selected_json,metadata_only,status,last_error,created_at,updated_at
		FROM disc_title_previews WHERE disc_key=?`, discKey).Scan(
		&row.DiscKey, &row.DriveID, &row.VolumeName, &row.MediaType, &row.TitlesJSON,
		&row.RecognitionJSON, &row.SelectedJSON, &row.MetadataOnly, &row.Status,
		&row.LastError, &row.CreatedAt, &row.UpdatedAt,
	)
	return row, err
}

func (s *Store) GetSelectedManualDiscTitlePreview(
	ctx context.Context,
	driveID, mediaID string,
) (DiscTitlePreviewRow, error) {
	var row DiscTitlePreviewRow
	err := s.db.QueryRowContext(ctx, `
		SELECT p.disc_key,p.drive_id,p.volume_name,p.media_type,p.titles_json,p.recognition_json,
		       p.selected_json,p.metadata_only,p.status,p.last_error,p.created_at,p.updated_at
		FROM disc_title_previews p
		JOIN disc_reread_requests r ON r.disc_key=p.disc_key
		WHERE p.drive_id=? AND r.expected_media_id=? AND p.metadata_only=1 AND p.status='selected'
		ORDER BY p.updated_at DESC,p.created_at DESC,p.rowid DESC LIMIT 1`,
		driveID, mediaID,
	).Scan(
		&row.DiscKey, &row.DriveID, &row.VolumeName, &row.MediaType, &row.TitlesJSON,
		&row.RecognitionJSON, &row.SelectedJSON, &row.MetadataOnly, &row.Status,
		&row.LastError, &row.CreatedAt, &row.UpdatedAt,
	)
	return row, err
}

func (s *Store) ListDiscTitlePreviews(ctx context.Context) ([]DiscTitlePreviewRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.disc_key,p.drive_id,p.volume_name,p.media_type,p.titles_json,p.recognition_json,
		       p.selected_json,p.metadata_only,p.status,p.last_error,p.created_at,p.updated_at
		FROM disc_title_previews p
		WHERE p.rowid=(
			SELECT latest.rowid FROM disc_title_previews latest
			WHERE latest.drive_id=p.drive_id
			ORDER BY latest.created_at DESC,latest.updated_at DESC,latest.rowid DESC LIMIT 1
		)
		ORDER BY p.created_at DESC,p.rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var previews []DiscTitlePreviewRow
	for rows.Next() {
		var row DiscTitlePreviewRow
		if err := rows.Scan(
			&row.DiscKey, &row.DriveID, &row.VolumeName, &row.MediaType, &row.TitlesJSON,
			&row.RecognitionJSON, &row.SelectedJSON, &row.MetadataOnly, &row.Status,
			&row.LastError, &row.CreatedAt, &row.UpdatedAt,
		); err != nil {
			return nil, err
		}
		previews = append(previews, row)
	}
	return previews, rows.Err()
}

func (s *Store) SaveDiscTitlePreview(
	ctx context.Context,
	discKey, driveID, volumeName, mediaType, titlesJSON string,
) error {
	return s.SaveDiscTitlePreviewWithMetadata(
		ctx, discKey, driveID, volumeName, mediaType, titlesJSON, "", "", false)
}

func (s *Store) SaveDiscTitlePreviewWithMetadata(
	ctx context.Context,
	discKey, driveID, volumeName, mediaType, titlesJSON, recognitionJSON, lastError string,
	metadataOnly bool,
) error {
	if strings.TrimSpace(discKey) == "" || strings.TrimSpace(driveID) == "" {
		return errors.New("disc key and drive id are required")
	}
	if mediaType != "dvd" && mediaType != "bluray" && mediaType != "unknown" {
		return fmt.Errorf("unsupported disc media type %q", mediaType)
	}
	if recognitionJSON == "" {
		recognitionJSON = "{}"
	}
	if !json.Valid([]byte(recognitionJSON)) {
		return errors.New("disc recognition metadata is invalid JSON")
	}
	if len(lastError) > 1024 {
		lastError = lastError[:1024]
	}
	var titles []struct {
		ID        string `json:"id"`
		SizeBytes int64  `json:"size_bytes"`
	}
	if err := json.Unmarshal([]byte(titlesJSON), &titles); err != nil || len(titles) == 0 {
		return errors.New("disc title metadata must be a non-empty JSON array")
	}
	seen := make(map[string]bool, len(titles))
	for _, title := range titles {
		if strings.TrimSpace(title.ID) == "" || title.SizeBytes < 0 || seen[title.ID] {
			return errors.New("disc title metadata contains an invalid or duplicate title")
		}
		seen[title.ID] = true
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var exists bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM disc_title_previews WHERE disc_key=?)`, discKey,
	).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrDiscTitlePreviewExists
	}
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM disc_title_previews WHERE drive_id=? AND status='reading')`,
		driveID,
	).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrDiscTitlePreviewExists
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM disc_title_previews WHERE drive_id=? AND disc_key<>?`,
		driveID, discKey,
	); err != nil {
		return err
	}

	now := time.Now().Unix()
	result, err := tx.ExecContext(ctx, `
		INSERT INTO disc_title_previews
			(disc_key,drive_id,volume_name,media_type,titles_json,recognition_json,
			 metadata_only,last_error,status,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?, 'awaiting_selection',?,?)
		ON CONFLICT(disc_key) DO NOTHING`,
		discKey, driveID, volumeName, mediaType, titlesJSON, recognitionJSON,
		metadataOnly, lastError, now, now)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscTitlePreviewExists
	}
	return tx.Commit()
}

func (s *Store) SelectDiscTitles(ctx context.Context, discKey string, titleIDs []string) error {
	if len(titleIDs) == 0 {
		return fmt.Errorf("%w: at least one disc title must be selected", ErrInvalidDiscTitleSelection)
	}
	preview, err := s.GetDiscTitlePreview(ctx, discKey)
	if err != nil {
		return err
	}
	if preview.Status != "awaiting_selection" && preview.Status != "selected" {
		return ErrDiscTitlePreviewNotSelectable
	}
	var titles []struct {
		ID string `json:"id"`
	}

	if err := json.Unmarshal([]byte(preview.TitlesJSON), &titles); err != nil {
		return fmt.Errorf("decode stored disc title metadata: %w", err)
	}
	available := make(map[string]bool, len(titles))
	for _, title := range titles {
		available[title.ID] = true
	}
	seen := make(map[string]bool, len(titleIDs))
	normalized := make([]string, 0, len(titleIDs))
	for _, id := range titleIDs {
		id = strings.TrimSpace(id)
		if !available[id] || seen[id] {
			return fmt.Errorf("%w: invalid or duplicate title %q", ErrInvalidDiscTitleSelection, id)
		}
		seen[id] = true
		normalized = append(normalized, id)
	}
	selectedJSON, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_title_previews SET selected_json=?,status='selected',last_error='',updated_at=?
		WHERE disc_key=? AND status IN ('awaiting_selection','selected')`,
		string(selectedJSON), time.Now().Unix(), discKey)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscTitlePreviewNotSelectable
	}
	return nil
}

func (s *Store) DeleteFailedDiscRead(ctx context.Context, discKey string) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM disc_read_jobs
		WHERE disc_key=? AND status='failed'
		  AND NOT EXISTS(SELECT 1 FROM disc_jobs WHERE disc_key=?)`,
		discKey, discKey)
	return err
}

func (s *Store) ClaimDiscTitlePreview(ctx context.Context, discKey string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_title_previews SET status='reading',updated_at=?
		WHERE disc_key=? AND status='selected'`, time.Now().Unix(), discKey)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected != 0, err
}

func (s *Store) ResetDiscTitlePreview(ctx context.Context, discKey, lastError string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE disc_title_previews SET status='awaiting_selection',last_error=?,updated_at=?
		WHERE disc_key=? AND status='reading'`, lastError, time.Now().Unix(), discKey)
	return err
}

func (s *Store) RecoverInterruptedDiscTitlePreviews(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE disc_title_previews SET status='selected',updated_at=?
		WHERE status='reading'`, time.Now().Unix())
	return err
}

func (s *Store) DeleteDiscTitlePreview(ctx context.Context, discKey string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM disc_title_previews WHERE disc_key=?`, discKey)
	return err
}

func (s *Store) DeleteDiscTitlePreviewsForDriveExcept(ctx context.Context, driveID, discKey string) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM disc_title_previews
		WHERE drive_id=? AND disc_key<>? AND status<>'reading'`, driveID, discKey)
	return err
}
