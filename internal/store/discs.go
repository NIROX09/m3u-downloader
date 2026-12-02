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

var ErrInvalidDiscMode = errors.New("disc mode must be batch, quick, or selective")
var ErrDiscJobNotEditable = errors.New("disc job is not editable")
var ErrDiscJobNotDeletable = errors.New("only completed disc jobs can be deleted")
var ErrDiscJobNotRetryable = errors.New("disc job is not retryable")
var ErrDiscReadNotActive = errors.New("disc read job is not active")
var ErrDiscReadStopped = errors.New("disc read was stopped by the user")
var ErrDiscRereadAlreadyQueued = errors.New("a disc reread is already queued for this drive")

type DiscRereadRequest struct {
	ID              int64
	DiscKey         string
	DriveID         string
	RequestType     string
	ExpectedMediaID string
	VolumeName      string
}

type DiscJobRow struct {
	ID              int64  `json:"id"`
	DiscKey         string `json:"disc_key"`
	MediaType       string `json:"media_type"`
	Mode            string `json:"mode"`
	ItemType        string `json:"item_type"`
	Title           string `json:"title"`
	ParentTitle     string `json:"parent_title"`
	ExtraScope      string `json:"extra_scope"`
	ExtraCategory   string `json:"extra_category"`
	Year            int    `json:"year"`
	SeriesTitle     string `json:"series_title"`
	SeasonNumber    int    `json:"season_number"`
	EpisodeNumber   int    `json:"episode_number"`
	RecognitionJSON string `json:"recognition_json"`
	Excluded        bool   `json:"excluded"`
	ManifestPath    string `json:"manifest_path"`
	SourcePath      string `json:"source_path"`
	DestPath        string `json:"dest_path"`
	Status          string `json:"status"`
	Phase           string `json:"phase"`
	ProgressBytes   int64  `json:"progress_bytes"`
	TotalBytes      int64  `json:"total_bytes"`
	LastError       string `json:"last_error"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

type DiscReadJobRow struct {
	DiscKey       string `json:"disc_key"`
	DriveID       string `json:"drive_id"`
	VolumeName    string `json:"volume_name"`
	MediaType     string `json:"media_type"`
	Status        string `json:"status"`
	Phase         string `json:"phase"`
	ProgressBytes int64  `json:"progress_bytes"`
	TotalBytes    int64  `json:"total_bytes"`
	LastError     string `json:"last_error"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

type NewDiscJob struct {
	DiscKey         string
	MediaType       string
	Mode            string
	ItemType        string
	Title           string
	ParentTitle     string
	ExtraScope      string
	ExtraCategory   string
	Year            int
	SeriesTitle     string
	SeasonNumber    int
	EpisodeNumber   int
	RecognitionJSON string
	ManifestPath    string
	SourcePath      string
	DestPath        string
	TotalBytes      int64
}

type DiscJobMapping struct {
	ItemType      string `json:"item_type"`
	Title         string `json:"title"`
	ParentTitle   string `json:"parent_title"`
	ExtraScope    string `json:"extra_scope"`
	ExtraCategory string `json:"extra_category"`
	Year          int    `json:"year"`
	SeriesTitle   string `json:"series_title"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	DestPath      string `json:"destination_path"`
	Excluded      bool   `json:"excluded"`
}

type DiscJobMappingUpdate struct {
	ID      int64
	Mapping DiscJobMapping
}

type CompletedDiscJobMappingUpdate struct {
	ID                 int64
	Mapping            DiscJobMapping
	TransferSourcePath string
	Requeue            bool
}

func (s *Store) GetDiscMode(ctx context.Context) (string, error) {
	var mode string
	err := s.db.QueryRowContext(ctx, `SELECT mode FROM disc_preferences WHERE id=1`).Scan(&mode)
	return mode, err
}

func (s *Store) DiscKeyExists(ctx context.Context, discKey string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM disc_jobs WHERE disc_key=?)
		        OR EXISTS(SELECT 1 FROM disc_read_jobs WHERE disc_key=? AND status='staged')`,
		discKey, discKey,
	).Scan(&exists)
	return exists, err
}

func (s *Store) QueueDiscReread(
	ctx context.Context,
	driveID, mediaID, volumeName string,
) (int64, error) {
	return s.queueDiscReread(ctx, "read", driveID, mediaID, volumeName)
}

func (s *Store) QueueDiscMetadataReread(
	ctx context.Context,
	driveID, mediaID, volumeName string,
) (int64, error) {
	return s.queueDiscReread(ctx, "metadata", driveID, mediaID, volumeName)
}

func (s *Store) queueDiscReread(
	ctx context.Context,
	requestType, driveID, mediaID, volumeName string,
) (int64, error) {
	if requestType != "read" && requestType != "metadata" {
		return 0, errors.New("disc reread type must be read or metadata")
	}
	driveID = strings.TrimSpace(driveID)
	if driveID == "" || (strings.TrimSpace(mediaID) == "" && strings.TrimSpace(volumeName) == "") {
		return 0, errors.New("drive id and disc identity are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var exists bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM disc_reread_requests
		  WHERE drive_id=? AND status IN ('pending','active'))`, driveID,
	).Scan(&exists); err != nil {
		return 0, err
	}
	if exists {
		return 0, ErrDiscRereadAlreadyQueued
	}
	now := time.Now().Unix()
	result, err := tx.ExecContext(ctx, `
		INSERT INTO disc_reread_requests(
			disc_key,drive_id,request_type,expected_media_id,volume_name,status,created_at,updated_at
		) VALUES(?,?,?,?,?, 'pending',?,?)`,
		fmt.Sprintf("MANUAL-REREAD:%d", time.Now().UnixNano()),
		driveID, requestType, strings.TrimSpace(mediaID), strings.TrimSpace(volumeName), now, now)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	discKey := fmt.Sprintf("MANUAL-REREAD:%d", id)
	if _, err := tx.ExecContext(ctx,
		`UPDATE disc_reread_requests SET disc_key=? WHERE id=?`, discKey, id); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func (s *Store) ClaimDiscReread(ctx context.Context, driveID string) (*DiscRereadRequest, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var request DiscRereadRequest
	err = tx.QueryRowContext(ctx, `
		SELECT id,disc_key,drive_id,request_type,expected_media_id,volume_name
		FROM disc_reread_requests
		WHERE drive_id=? AND status='pending'
		ORDER BY id LIMIT 1`, strings.TrimSpace(driveID)).Scan(
		&request.ID, &request.DiscKey, &request.DriveID, &request.RequestType,
		&request.ExpectedMediaID, &request.VolumeName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE disc_reread_requests SET status='active',last_error='',updated_at=?
		WHERE id=? AND status='pending'`, time.Now().Unix(), request.ID)
	if err != nil {
		return nil, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, errors.New("disc reread request could not be claimed")
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &request, nil
}

func (s *Store) CompleteDiscReread(ctx context.Context, id int64) error {
	return s.finishDiscReread(ctx, id, "completed", "")
}

func (s *Store) FailDiscReread(ctx context.Context, id int64, message string) error {
	if len(message) > 1024 {
		message = message[:1024]
	}
	return s.finishDiscReread(ctx, id, "failed", message)
}

func (s *Store) finishDiscReread(ctx context.Context, id int64, status, message string) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_reread_requests SET status=?,last_error=?,updated_at=?
		WHERE id=? AND status='active'`, status, message, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return errors.New("active disc reread request not found")
	}
	return nil
}

func (s *Store) RecoverInterruptedDiscRereads(ctx context.Context) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_reread_requests SET status='pending',last_error='',updated_at=?
		WHERE status='active'`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) HasActiveDiscReread(ctx context.Context, driveID string) (bool, error) {
	var active bool
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM disc_reread_requests
			WHERE drive_id=? AND status IN ('pending','active'))`,
		strings.TrimSpace(driveID)).Scan(&active)
	return active, err
}

func (s *Store) IsDiscRereadActive(ctx context.Context, id int64) (bool, error) {
	var active bool
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM disc_reread_requests WHERE id=? AND status='active')`,
		id).Scan(&active)
	return active, err
}

func (s *Store) StopDiscReads(ctx context.Context) (int64, int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	readResult, err := tx.ExecContext(ctx, `
		UPDATE disc_read_jobs SET status='failed',phase='stopped',
			last_error='Disc-Lesevorgang vom Benutzer gestoppt',updated_at=?
		WHERE status='reading'`, now)
	if err != nil {
		return 0, 0, err
	}
	stoppedReads, err := readResult.RowsAffected()
	if err != nil {
		return 0, 0, err
	}

	rereadResult, err := tx.ExecContext(ctx, `
		UPDATE disc_reread_requests SET status='failed',
			last_error='Disc-Lesevorgang vom Benutzer gestoppt',updated_at=?
		WHERE status IN ('pending','active')`, now)
	if err != nil {
		return 0, 0, err
	}
	stoppedRequests, err := rereadResult.RowsAffected()
	if err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return stoppedReads, stoppedRequests, nil
}

func (s *Store) BeginDiscRead(ctx context.Context, discKey, driveID, volumeName string) (bool, error) {
	if discKey == "" || driveID == "" {
		return false, errors.New("disc key and drive id are required")
	}
	now := time.Now().Unix()
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO disc_read_jobs(disc_key,drive_id,volume_name,status,phase,created_at,updated_at)
		VALUES(?,?,?,'reading','inspect',?,?)
		ON CONFLICT(disc_key) DO UPDATE SET
			drive_id=excluded.drive_id,volume_name=excluded.volume_name,
			status='reading',phase='inspect',progress_bytes=0,total_bytes=0,
			last_error='',created_at=excluded.created_at,updated_at=excluded.updated_at
		WHERE disc_read_jobs.status='failed'`,
		discKey, driveID, volumeName, now, now)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

func (s *Store) UpdateDiscReadProgress(ctx context.Context, discKey, mediaType string, got, total int64) error {
	if got < 0 || total < 0 || (total > 0 && got > total) {
		return errors.New("invalid disc read progress")
	}
	if mediaType != "dvd" && mediaType != "bluray" && mediaType != "unknown" {
		return fmt.Errorf("unsupported disc media type %q", mediaType)
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_read_jobs SET media_type=?,phase='reading',
			progress_bytes=?,total_bytes=?,updated_at=?
		WHERE disc_key=? AND status='reading'`,
		mediaType, got, total, time.Now().Unix(), discKey)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		var status, phase string
		err := s.db.QueryRowContext(ctx, `
			SELECT status,phase FROM disc_read_jobs WHERE disc_key=?`, discKey,
		).Scan(&status, &phase)
		if err == nil && status == "failed" && phase == "stopped" {
			return ErrDiscReadStopped
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return ErrDiscReadNotActive
	}
	return nil
}

func (s *Store) CompleteDiscRead(ctx context.Context, discKey, mediaType string) error {
	if mediaType != "dvd" && mediaType != "bluray" && mediaType != "unknown" {
		return fmt.Errorf("unsupported disc media type %q", mediaType)
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_read_jobs SET status='staged',phase='staged',media_type=?,
			progress_bytes=total_bytes,last_error='',updated_at=?
		WHERE disc_key=? AND status IN ('reading','failed') AND phase!='stopped'`,
		mediaType, time.Now().Unix(), discKey)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscReadNotActive
	}
	return nil
}

func (s *Store) FailDiscRead(ctx context.Context, discKey, message string) error {
	if len(message) > 1024 {
		message = message[:1024]
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_read_jobs SET status='failed',phase='failed',last_error=?,updated_at=?
		WHERE disc_key=? AND status='reading'`,
		message, time.Now().Unix(), discKey)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscReadNotActive
	}
	return nil
}

func (s *Store) RecoverInterruptedDiscReads(ctx context.Context) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_read_jobs SET status='failed',phase='failed',
			last_error='MakeMKV read was interrupted by a process restart',updated_at=?
		WHERE status='reading'`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) ListDiscReadJobs(ctx context.Context) ([]DiscReadJobRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT disc_key,drive_id,volume_name,media_type,status,phase,progress_bytes,total_bytes,
		       last_error,created_at,updated_at
		FROM disc_read_jobs ORDER BY updated_at DESC LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []DiscReadJobRow
	for rows.Next() {
		var job DiscReadJobRow
		if err := rows.Scan(
			&job.DiscKey, &job.DriveID, &job.VolumeName, &job.MediaType,
			&job.Status, &job.Phase, &job.ProgressBytes, &job.TotalBytes,
			&job.LastError, &job.CreatedAt, &job.UpdatedAt,
		); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Store) SetDiscMode(ctx context.Context, mode string) error {
	if mode != "batch" && mode != "quick" && mode != "selective" {
		return ErrInvalidDiscMode
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO disc_preferences(id,mode) VALUES(1,?)
		ON CONFLICT(id) DO UPDATE SET mode=excluded.mode`, mode)
	return err
}

// CreateDiscJob queues a successfully staged disc title for direct transfer.
// It never accepts a job without a local source.
func (s *Store) CreateDiscJob(ctx context.Context, input NewDiscJob) (int64, error) {
	ids, err := s.CreateDiscJobs(ctx, []NewDiscJob{input})
	if err != nil {
		return 0, err
	}
	return ids[0], nil
}

func (s *Store) CreateDiscJobs(ctx context.Context, inputs []NewDiscJob) ([]int64, error) {
	if len(inputs) == 0 {
		return nil, errors.New("at least one staged disc title is required")
	}
	for _, input := range inputs {
		if err := validateNewDiscJob(input); err != nil {
			return nil, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	ids := make([]int64, 0, len(inputs))
	now := time.Now().Unix()
	for _, input := range inputs {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO disc_jobs(
				disc_key,media_type,mode,item_type,title,parent_title,extra_scope,extra_category,
				year,series_title,season_number,episode_number,recognition_json,manifest_path,
				source_path,dest_path,status,phase,
				total_bytes,created_at,updated_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending','staged',?,?,?)`,
			input.DiscKey, input.MediaType, input.Mode, input.ItemType, input.Title,
			input.ParentTitle, input.ExtraScope, input.ExtraCategory,
			nullableInt(input.Year), input.SeriesTitle, nullableInt(input.SeasonNumber),
			nullableInt(input.EpisodeNumber), input.RecognitionJSON, input.ManifestPath,
			input.SourcePath, input.DestPath,
			input.TotalBytes, now, now)
		if err != nil {
			return nil, fmt.Errorf("insert disc job: %w", err)
		}
		id, err := result.LastInsertId()
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ids, nil
}

func validateNewDiscJob(input NewDiscJob) error {
	if input.DiscKey == "" || input.SourcePath == "" {
		return errors.New("disc key and staged source path are required")
	}
	if len(input.RecognitionJSON) > 16*1024 {
		return errors.New("disc identification metadata exceeds 16384 bytes")
	}
	if input.MediaType != "dvd" && input.MediaType != "bluray" && input.MediaType != "unknown" {
		return fmt.Errorf("unsupported disc media type %q", input.MediaType)
	}
	if input.Mode != "batch" && input.Mode != "quick" {
		return ErrInvalidDiscMode
	}
	if input.ItemType != "movie" && input.ItemType != "episode" &&
		input.ItemType != "extra" && input.ItemType != "unknown" {
		return fmt.Errorf("unsupported disc item type %q", input.ItemType)
	}
	if input.TotalBytes < 0 {
		return errors.New("disc source size cannot be negative")
	}
	return nil
}

func nullableInt(value int) any {
	if value == 0 {
		return nil
	}
	return value
}

func (s *Store) ListDiscJobs(ctx context.Context) ([]DiscJobRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,disc_key,media_type,mode,item_type,title,parent_title,extra_scope,extra_category,
		       COALESCE(year,0),
		       series_title,COALESCE(season_number,0),COALESCE(episode_number,0),recognition_json,
		       excluded,manifest_path,source_path,dest_path,status,phase,progress_bytes,total_bytes,
		       last_error,created_at,updated_at
		FROM disc_jobs
		ORDER BY CASE status WHEN 'active' THEN 0 WHEN 'pending' THEN 1
		                     WHEN 'failed' THEN 2 WHEN 'completed' THEN 3 ELSE 4 END,
		         created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []DiscJobRow
	for rows.Next() {
		var job DiscJobRow
		if err := rows.Scan(
			&job.ID, &job.DiscKey, &job.MediaType, &job.Mode, &job.ItemType,
			&job.Title, &job.ParentTitle, &job.ExtraScope, &job.ExtraCategory, &job.Year,
			&job.SeriesTitle, &job.SeasonNumber, &job.EpisodeNumber, &job.RecognitionJSON,
			&job.Excluded, &job.ManifestPath, &job.SourcePath, &job.DestPath, &job.Status,
			&job.Phase, &job.ProgressBytes, &job.TotalBytes, &job.LastError,
			&job.CreatedAt, &job.UpdatedAt,
		); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Store) ClearDiscHistory(ctx context.Context) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM disc_jobs WHERE status='completed'`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) DeleteCompletedDiscJob(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("disc job id must be positive")
	}
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM disc_jobs WHERE id=? AND status='completed'`, id)
	if err != nil {
		return err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if deleted == 1 {
		return nil
	}

	var status string
	err = s.db.QueryRowContext(ctx, `SELECT status FROM disc_jobs WHERE id=?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return sql.ErrNoRows
	}
	if err != nil {
		return err
	}
	return ErrDiscJobNotDeletable
}

func (s *Store) ClaimNextDiscJob(ctx context.Context) (*DiscJobRow, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `
		UPDATE disc_jobs
		SET status='active',phase='metadata',last_error='',updated_at=?
		WHERE id=(
			SELECT id FROM disc_jobs
			WHERE status='pending' AND phase='staged'
			  AND item_type!='unknown' AND dest_path!='' AND excluded=0
			ORDER BY created_at,id LIMIT 1
		)
		AND status='pending' AND phase='staged'
		RETURNING id`, time.Now().Unix()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	job, err := s.GetDiscJob(ctx, id)
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (s *Store) GetDiscJob(ctx context.Context, id int64) (DiscJobRow, error) {
	var job DiscJobRow
	err := s.db.QueryRowContext(ctx, `
		SELECT id,disc_key,media_type,mode,item_type,title,parent_title,extra_scope,extra_category,
		       COALESCE(year,0),series_title,COALESCE(season_number,0),
		       COALESCE(episode_number,0),recognition_json,excluded,manifest_path,source_path,dest_path,status,phase,
		       progress_bytes,total_bytes,last_error,created_at,updated_at
		FROM disc_jobs WHERE id=?`, id).Scan(
		&job.ID, &job.DiscKey, &job.MediaType, &job.Mode, &job.ItemType,
		&job.Title, &job.ParentTitle, &job.ExtraScope, &job.ExtraCategory, &job.Year,
		&job.SeriesTitle, &job.SeasonNumber, &job.EpisodeNumber, &job.RecognitionJSON, &job.Excluded,
		&job.ManifestPath, &job.SourcePath,
		&job.DestPath, &job.Status, &job.Phase, &job.ProgressBytes, &job.TotalBytes,
		&job.LastError, &job.CreatedAt, &job.UpdatedAt)
	return job, err
}

func (s *Store) UpdateDiscJobRecognition(ctx context.Context, id int64, recognitionJSON string) error {
	if id <= 0 {
		return errors.New("disc job id must be positive")
	}
	if len(recognitionJSON) == 0 || len(recognitionJSON) > 16*1024 || !json.Valid([]byte(recognitionJSON)) {
		return errors.New("disc identification metadata must be valid JSON of at most 16384 bytes")
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs SET recognition_json=?,updated_at=?
		WHERE id=? AND recognition_json=''`,
		recognitionJSON, time.Now().Unix(), id)
	return err
}

func (s *Store) ReplaceDiscJobRecognition(
	ctx context.Context,
	id int64,
	expectedJSON string,
	recognitionJSON string,
) error {
	if id <= 0 {
		return errors.New("disc job id must be positive")
	}
	if len(expectedJSON) == 0 || !json.Valid([]byte(expectedJSON)) {
		return errors.New("expected disc identification metadata must be valid JSON")
	}
	if len(recognitionJSON) == 0 || len(recognitionJSON) > 16*1024 || !json.Valid([]byte(recognitionJSON)) {
		return errors.New("disc identification metadata must be valid JSON of at most 16384 bytes")
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs SET recognition_json=?,updated_at=?
		WHERE id=? AND recognition_json=?`,
		recognitionJSON, time.Now().Unix(), id, expectedJSON)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return errors.New("disc identification metadata changed before it could be refreshed")
	}
	return nil
}

func (s *Store) GetDiscJobStatus(ctx context.Context, id int64) (string, error) {
	var status string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM disc_jobs WHERE id=?`, id).Scan(&status)
	return status, err
}

func (s *Store) SetDiscJobPhase(ctx context.Context, id int64, phase string) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs SET phase=?,updated_at=?
		WHERE id=? AND status='active'`, phase, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscJobNotEditable
	}
	return nil
}

func (s *Store) UpdateDiscJobProgress(ctx context.Context, id int64, got, total int64) error {
	if got < 0 || total < 0 || (total > 0 && got > total) {
		return errors.New("invalid disc job progress")
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs SET progress_bytes=?,total_bytes=?,updated_at=?
		WHERE id=? AND status='active'`, got, total, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscJobNotEditable
	}
	return nil
}

func (s *Store) CompleteDiscJob(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs
		SET status='completed',phase='completed',progress_bytes=total_bytes,
		    last_error='',updated_at=?
		WHERE id=? AND status='active'`, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscJobNotEditable
	}
	return nil
}

func (s *Store) FailDiscJob(ctx context.Context, id int64, message string) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs
		SET status='failed',last_error=?,updated_at=?
		WHERE id=? AND status='active'`, message, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscJobNotEditable
	}
	return nil
}

func (s *Store) RequeueInterruptedDiscJobs(ctx context.Context) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs
		SET status='pending',phase='staged',progress_bytes=0,
		    last_error='interrupted during processing',updated_at=?
		WHERE status='active'`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) RequeueDiscJob(ctx context.Context, id int64, reason string) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs
		SET status='pending',phase='staged',progress_bytes=0,last_error=?,updated_at=?
		WHERE id=? AND status='active'`, reason, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscJobNotEditable
	}
	return nil
}

func (s *Store) MapDiscJob(ctx context.Context, id int64, mapping DiscJobMapping) error {
	return s.MapDiscJobs(ctx, []DiscJobMappingUpdate{{ID: id, Mapping: mapping}})
}

func (s *Store) MapDiscJobs(ctx context.Context, updates []DiscJobMappingUpdate) error {
	if len(updates) == 0 {
		return errors.New("at least one disc job mapping is required")
	}
	seen := make(map[int64]struct{}, len(updates))
	for _, update := range updates {
		if err := validateDiscJobMapping(update.ID, update.Mapping); err != nil {
			return err
		}
		if _, exists := seen[update.ID]; exists {
			return fmt.Errorf("duplicate disc job mapping for id %d", update.ID)
		}
		seen[update.ID] = struct{}{}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	for _, update := range updates {
		mapping := update.Mapping
		result, err := tx.ExecContext(ctx, `
			UPDATE disc_jobs
			SET item_type=?,title=?,parent_title=?,extra_scope=?,extra_category=?,year=?,
			    series_title=?,season_number=?,episode_number=?,
			    dest_path=?,excluded=?,status='pending',phase='staged',last_error='',updated_at=?
			WHERE id=? AND status='pending' AND phase='staged'`,
			mapping.ItemType, mapping.Title, mapping.ParentTitle, mapping.ExtraScope,
			mapping.ExtraCategory, nullableInt(mapping.Year), mapping.SeriesTitle,
			nullableInt(mapping.SeasonNumber), nullableInt(mapping.EpisodeNumber),
			mapping.DestPath, mapping.Excluded, now, update.ID)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrDiscJobNotEditable
		}
	}
	return tx.Commit()
}

func (s *Store) ReassignDiscJobs(
	ctx context.Context,
	updates []CompletedDiscJobMappingUpdate,
) error {
	if len(updates) == 0 {
		return errors.New("at least one completed disc job mapping is required")
	}
	seen := make(map[int64]struct{}, len(updates))
	for _, update := range updates {
		if err := validateDiscJobMapping(update.ID, update.Mapping); err != nil {
			return err
		}
		if update.Mapping.Excluded {
			return errors.New("transferred disc files cannot be excluded without deleting their existing files")
		}
		if update.Requeue && strings.TrimSpace(update.TransferSourcePath) == "" {
			return errors.New("reassigned disc file requires its current source path")
		}
		if _, exists := seen[update.ID]; exists {
			return fmt.Errorf("duplicate completed disc job mapping for id %d", update.ID)
		}
		seen[update.ID] = struct{}{}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	for _, update := range updates {
		mapping := update.Mapping
		result, err := tx.ExecContext(ctx, `
			UPDATE disc_jobs
			SET item_type=?,title=?,parent_title=?,extra_scope=?,extra_category=?,year=?,
			    series_title=?,season_number=?,episode_number=?,dest_path=?,excluded=0,
			    source_path=CASE WHEN ?=1 THEN ? ELSE source_path END,
			    status=CASE WHEN ?=1 THEN 'pending' ELSE 'completed' END,
			    phase=CASE WHEN ?=1 THEN 'staged' ELSE 'completed' END,
			    progress_bytes=CASE WHEN ?=1 THEN 0 ELSE total_bytes END,
			    last_error='',updated_at=?
			WHERE id=? AND status IN ('completed','failed')`,
			mapping.ItemType, mapping.Title, mapping.ParentTitle, mapping.ExtraScope,
			mapping.ExtraCategory, nullableInt(mapping.Year), mapping.SeriesTitle,
			nullableInt(mapping.SeasonNumber), nullableInt(mapping.EpisodeNumber), mapping.DestPath,
			update.Requeue, update.TransferSourcePath, update.Requeue, update.Requeue,
			update.Requeue, now, update.ID)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrDiscJobNotEditable
		}
	}
	return tx.Commit()
}

func validateDiscJobMapping(id int64, mapping DiscJobMapping) error {
	if id <= 0 {
		return errors.New("disc job ID is required")
	}
	if mapping.Excluded {
		if mapping.ItemType != "unknown" || strings.TrimSpace(mapping.DestPath) != "" {
			return errors.New("excluded disc job must not have a media type or destination")
		}
		return nil
	}
	if strings.TrimSpace(mapping.DestPath) == "" {
		return errors.New("disc job destination is required")
	}
	switch mapping.ItemType {
	case "movie":
		if strings.TrimSpace(mapping.Title) == "" || mapping.Year < 0 {
			return errors.New("movie mapping requires a title and non-negative year")
		}
	case "episode":
		if strings.TrimSpace(mapping.SeriesTitle) == "" ||
			mapping.SeasonNumber < 0 || mapping.EpisodeNumber < 1 {
			return errors.New("episode mapping requires a series, non-negative season, and positive episode")
		}
	case "extra":
		if strings.TrimSpace(mapping.Title) == "" ||
			(mapping.ExtraScope != "movie" && mapping.ExtraScope != "series") {
			return errors.New("extra mapping requires a movie or series scope")
		}
		if mapping.ExtraCategory == "" {
			return errors.New("extra mapping requires a category")
		}
		if mapping.ExtraScope == "movie" && (mapping.ParentTitle == "" || mapping.Year < 0) {
			return errors.New("movie extra mapping requires a parent title and non-negative year")
		}
		if mapping.ExtraScope == "series" &&
			(mapping.SeriesTitle == "" || mapping.SeasonNumber < 0 || mapping.EpisodeNumber < 0) {
			return errors.New("extra mapping has invalid parent metadata")
		}
	default:
		return fmt.Errorf("unsupported disc item type %q", mapping.ItemType)
	}
	return nil
}

func (s *Store) CancelDiscJob(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs
		SET status='cancelled',last_error='',updated_at=?
		WHERE id=? AND status IN ('pending','active')`,
		time.Now().Unix(), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscJobNotEditable
	}
	return nil
}

func (s *Store) RetryDiscJob(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs
		SET status='pending',phase='staged',progress_bytes=0,last_error='',updated_at=?
		WHERE id=? AND status IN ('failed','cancelled')`,
		time.Now().Unix(), id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrDiscJobNotRetryable
	}
	return nil
}
