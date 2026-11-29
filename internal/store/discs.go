package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var ErrInvalidDiscMode = errors.New("disc mode must be batch or quick")
var ErrDiscJobNotEditable = errors.New("disc job is not editable")
var ErrDiscJobNotRetryable = errors.New("disc job is not retryable")

type DiscJobRow struct {
	ID            int64  `json:"id"`
	DiscKey       string `json:"disc_key"`
	MediaType     string `json:"media_type"`
	Mode          string `json:"mode"`
	ItemType      string `json:"item_type"`
	Title         string `json:"title"`
	ParentTitle   string `json:"parent_title"`
	ExtraScope    string `json:"extra_scope"`
	ExtraCategory string `json:"extra_category"`
	Year          int    `json:"year"`
	SeriesTitle   string `json:"series_title"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	SourcePath    string `json:"source_path"`
	DestPath      string `json:"dest_path"`
	Status        string `json:"status"`
	Phase         string `json:"phase"`
	ProgressBytes int64  `json:"progress_bytes"`
	TotalBytes    int64  `json:"total_bytes"`
	LastError     string `json:"last_error"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

type NewDiscJob struct {
	DiscKey       string
	MediaType     string
	Mode          string
	ItemType      string
	Title         string
	ParentTitle   string
	ExtraScope    string
	ExtraCategory string
	Year          int
	SeriesTitle   string
	SeasonNumber  int
	EpisodeNumber int
	SourcePath    string
	DestPath      string
	TotalBytes    int64
}

type DiscJobMapping struct {
	ItemType      string
	Title         string
	ParentTitle   string
	ExtraScope    string
	ExtraCategory string
	Year          int
	SeriesTitle   string
	SeasonNumber  int
	EpisodeNumber int
	DestPath      string
}

func (s *Store) GetDiscMode(ctx context.Context) (string, error) {
	var mode string
	err := s.db.QueryRowContext(ctx, `SELECT mode FROM disc_preferences WHERE id=1`).Scan(&mode)
	return mode, err
}

func (s *Store) SetDiscMode(ctx context.Context, mode string) error {
	if mode != "batch" && mode != "quick" {
		return ErrInvalidDiscMode
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO disc_preferences(id,mode) VALUES(1,?)
		ON CONFLICT(id) DO UPDATE SET mode=excluded.mode`, mode)
	return err
}

// CreateDiscJob queues a successfully staged disc title for identification,
// remux/transcode, and transfer. It never accepts a job without a local source.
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
				year,series_title,
				season_number,episode_number,source_path,dest_path,status,phase,
				total_bytes,created_at,updated_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending','staged',?,?,?)`,
			input.DiscKey, input.MediaType, input.Mode, input.ItemType, input.Title,
			input.ParentTitle, input.ExtraScope, input.ExtraCategory,
			nullableInt(input.Year), input.SeriesTitle, nullableInt(input.SeasonNumber),
			nullableInt(input.EpisodeNumber), input.SourcePath, input.DestPath,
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
		       series_title,COALESCE(season_number,0),COALESCE(episode_number,0),
		       source_path,dest_path,status,phase,progress_bytes,total_bytes,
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
			&job.SeriesTitle, &job.SeasonNumber,
			&job.EpisodeNumber, &job.SourcePath, &job.DestPath, &job.Status,
			&job.Phase, &job.ProgressBytes, &job.TotalBytes, &job.LastError,
			&job.CreatedAt, &job.UpdatedAt,
		); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Store) ClaimNextDiscJob(ctx context.Context) (*DiscJobRow, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `
		UPDATE disc_jobs
		SET status='active',phase='metadata',last_error='',updated_at=?
		WHERE id=(
			SELECT id FROM disc_jobs
			WHERE status='pending' AND phase='staged'
			  AND item_type!='unknown' AND dest_path!=''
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
		       COALESCE(episode_number,0),source_path,dest_path,status,phase,
		       progress_bytes,total_bytes,last_error,created_at,updated_at
		FROM disc_jobs WHERE id=?`, id).Scan(
		&job.ID, &job.DiscKey, &job.MediaType, &job.Mode, &job.ItemType,
		&job.Title, &job.ParentTitle, &job.ExtraScope, &job.ExtraCategory, &job.Year,
		&job.SeriesTitle, &job.SeasonNumber, &job.EpisodeNumber, &job.SourcePath,
		&job.DestPath, &job.Status, &job.Phase, &job.ProgressBytes, &job.TotalBytes,
		&job.LastError, &job.CreatedAt, &job.UpdatedAt)
	return job, err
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
	if id <= 0 || mapping.DestPath == "" || mapping.Title == "" {
		return errors.New("disc job, title, and destination are required")
	}
	switch mapping.ItemType {
	case "movie":
		if mapping.Year < 0 {
			return errors.New("movie year cannot be negative")
		}
	case "episode":
		if mapping.SeriesTitle == "" || mapping.SeasonNumber < 0 || mapping.EpisodeNumber < 1 {
			return errors.New("episode mapping requires series, non-negative season, and positive episode")
		}
	case "extra":
		if mapping.ExtraScope != "movie" && mapping.ExtraScope != "series" {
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
	result, err := s.db.ExecContext(ctx, `
		UPDATE disc_jobs
		SET item_type=?,title=?,parent_title=?,extra_scope=?,extra_category=?,year=?,
		    series_title=?,season_number=?,episode_number=?,
		    dest_path=?,status='pending',phase='staged',last_error='',updated_at=?
		WHERE id=? AND status='pending' AND phase='staged'`,
		mapping.ItemType, mapping.Title, mapping.ParentTitle, mapping.ExtraScope, mapping.ExtraCategory,
		nullableInt(mapping.Year), mapping.SeriesTitle,
		nullableInt(mapping.SeasonNumber), nullableInt(mapping.EpisodeNumber),
		mapping.DestPath, time.Now().Unix(), id)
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
