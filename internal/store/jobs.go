package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrAlreadyQueued is returned by EnqueueJob when the same (kind, source_id)
// is already in pending or active status. The caller can show a friendly
// "already queued" message instead of a raw SQL constraint error.
var ErrAlreadyQueued = errors.New("already queued")
var ErrInvalidJob = errors.New("invalid job")
var ErrJobNotAwaitingConfirmation = errors.New("job is not awaiting re-download confirmation")
var ErrJobNotRedownloadable = errors.New("job has no completed Mediathek download to replace")

const (
	SourceIPTV      = "iptv"
	SourceMediathek = "mediathek"
	SourceDisc      = "disc"
)

type JobRow struct {
	ID               int64
	Source           string
	Kind             string
	SourceID         int
	ContentType      string
	SeriesID         int
	SeasonNumber     int
	EpisodeNumber    int
	Status           string
	DestPath         string
	ProgressBytes    int64
	TotalBytes       int64
	Attempts         int
	LastError        string
	CreatedAt        int64
	StartedAt        *int64
	CompletedAt      *int64
	QueuePosition    int
	Phase            string
	PhaseStartedAt   *int64
	OverwriteAllowed bool
}

func (s *Store) EnqueueJob(ctx context.Context, kind string, sourceID int, destPath string) (int64, error) {
	contentType, err := contentTypeForKind(kind)
	if err != nil {
		return 0, err
	}
	return s.EnqueueSourceJob(ctx, SourceIPTV, kind, sourceID, contentType, destPath)
}

func (s *Store) EnqueueSourceJob(ctx context.Context, source, kind string, sourceID int, contentType, destPath string) (int64, error) {
	if !validJobSource(source) || sourceID <= 0 || strings.TrimSpace(destPath) == "" {
		return 0, ErrInvalidJob
	}
	expectedType, err := contentTypeForKind(kind)
	if err != nil || contentType != expectedType {
		return 0, ErrInvalidJob
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs(source,kind,source_id,content_type,status,dest_path,created_at)
		VALUES(?,?,?,?,?,?,?)`,
		source, kind, sourceID, contentType, "pending", destPath, time.Now().Unix())
	if err != nil {
		// modernc.org/sqlite reports unique-violation as a string match in
		// the error text — there's no typed sentinel we can errors.Is on.
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return 0, ErrAlreadyQueued
		}
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) EnqueueEpisodeJob(ctx context.Context, destPath string, episode EpisodeRow) (int64, error) {
	return s.EnqueueSourceEpisodeJob(ctx, SourceIPTV, destPath, episode)
}

func (s *Store) EnqueueSourceEpisodeJob(ctx context.Context, source, destPath string, episode EpisodeRow) (int64, error) {
	if !validJobSource(source) || episode.EpisodeID <= 0 || strings.TrimSpace(destPath) == "" {
		return 0, ErrInvalidJob
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs(
			source,kind,source_id,content_type,status,dest_path,series_id,season_number,episode_number,created_at
		)
		VALUES(?,'episode',?,'series_episode',?,?,?,?,?,?)`,
		source, episode.EpisodeID, "pending", destPath,
		episode.SeriesID, episode.SeasonNumber, episode.EpisodeNum,
		time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return 0, ErrAlreadyQueued
		}
		return 0, err
	}
	return res.LastInsertId()
}

func validJobSource(source string) bool {
	return source == SourceIPTV || source == SourceMediathek || source == SourceDisc
}

func contentTypeForKind(kind string) (string, error) {
	switch kind {
	case "vod":
		return "movie", nil
	case "episode":
		return "series_episode", nil
	default:
		return "", ErrInvalidJob
	}
}

// JobStatusBySource returns a map keyed by "kind:source_id" → status for every
// job in the queue. Used by the search/browse views to show queued/done
// badges next to titles.
func (s *Store) JobStatusBySource(ctx context.Context) (map[string]string, error) {
	return s.JobStatusByMediaSource(ctx, SourceIPTV)
}

func (s *Store) JobStatusByMediaSource(ctx context.Context, source string) (map[string]string, error) {
	if !validJobSource(source) {
		return nil, fmt.Errorf("unsupported job source %q", source)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT kind, source_id, status FROM jobs WHERE source=?`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var kind, status string
		var sourceID int
		if err := rows.Scan(&kind, &sourceID, &status); err != nil {
			return nil, err
		}
		// Keep the most "active" status if the same source has multiple
		// historical job rows (e.g. a failed retry plus a completed run).
		key := JobStatusKey(kind, sourceID)
		if priority(status) > priority(out[key]) {
			out[key] = status
		}
	}
	return out, rows.Err()
}

func (s *Store) CompletedJobKeysBySource(ctx context.Context, source string) (map[string]bool, error) {
	if !validJobSource(source) {
		return nil, fmt.Errorf("unsupported job source %q", source)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT kind,source_id FROM jobs WHERE source=? AND status='completed'`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var kind string
		var sourceID int
		if err := rows.Scan(&kind, &sourceID); err != nil {
			return nil, err
		}
		out[JobStatusKey(kind, sourceID)] = true
	}
	return out, rows.Err()
}

// JobStatusKey is the canonical map key for JobStatusBySource. Exported so
// the TUI can build keys cheaply for individual lookups.
func JobStatusKey(kind string, sourceID int) string {
	return kind + ":" + strconv.Itoa(sourceID)
}

// priority orders statuses for the "most prominent" rule in JobStatusBySource.
// active > pending > failed > completed > cancelled > "".
func priority(status string) int {
	switch status {
	case "active":
		return 5
	case "pending":
		return 4
	case "failed":
		return 3
	case "completed":
		return 2
	case "cancelled":
		return 1
	}
	return 0
}

func (s *Store) ClaimNext(ctx context.Context) (*JobRow, error) {
	return s.claimNext(ctx, "")
}

func (s *Store) ClaimNextForSource(ctx context.Context, source string) (*JobRow, error) {
	if !validJobSource(source) {
		return nil, fmt.Errorf("unsupported job source %q", source)
	}
	return s.claimNext(ctx, source)
}

func (s *Store) claimNext(ctx context.Context, source string) (*JobRow, error) {
	sourceFilter := ""
	now := time.Now().Unix()
	args := []any{now}
	if source != "" {
		sourceFilter = " AND source=?"
		args = append(args, source)
	}
	var j JobRow
	err := s.db.QueryRowContext(ctx, `
		UPDATE jobs SET status='active', started_at=?
		WHERE id=(
			SELECT id FROM jobs
			WHERE status='pending' AND COALESCE(phase,'')!='awaiting_confirmation'`+sourceFilter+`
			ORDER BY CASE WHEN queue_position > 0 THEN queue_position ELSE created_at END ASC,
			         created_at ASC, id ASC
			LIMIT 1
		) AND status='pending'
		RETURNING id,source,kind,source_id,content_type,COALESCE(dest_path,''),attempts,
		          COALESCE(series_id,0),COALESCE(season_number,0),COALESCE(episode_number,0),
		          queue_position,COALESCE(phase,'queued'),phase_started_at,overwrite_allowed!=0`,
		args...).Scan(
		&j.ID, &j.Source, &j.Kind, &j.SourceID, &j.ContentType, &j.DestPath, &j.Attempts,
		&j.SeriesID, &j.SeasonNumber, &j.EpisodeNumber,
		&j.QueuePosition, &j.Phase, &j.PhaseStartedAt, &j.OverwriteAllowed,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j.Status = "active"
	j.StartedAt = &now
	return &j, nil
}

func (s *Store) UpdateProgress(ctx context.Context, id int64, progress, total int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET progress_bytes=?, total_bytes=? WHERE id=?`, progress, total, id)
	return err
}

func (s *Store) SetJobPhase(ctx context.Context, id int64, phase string) error {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET phase=?, phase_started_at=? WHERE id=?`, phase, now, id)
	return err
}

func (s *Store) ConfirmMediathekRedownload(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE jobs
		SET phase='queued', overwrite_allowed=1
		WHERE id=? AND source=? AND status='pending' AND phase='awaiting_confirmation'`,
		id, SourceMediathek)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrJobNotAwaitingConfirmation
	}
	return nil
}

func (s *Store) RequestMediathekJobRedownload(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE jobs
		SET status='pending', phase='awaiting_confirmation', overwrite_allowed=0,
		    attempts=0, progress_bytes=0, last_error=NULL,
		    started_at=NULL, completed_at=NULL, phase_started_at=NULL
		WHERE id=? AND source=? AND status IN ('failed','cancelled')
		  AND EXISTS (
		    SELECT 1 FROM jobs completed
		    WHERE completed.source=jobs.source AND completed.kind=jobs.kind
		      AND completed.source_id=jobs.source_id AND completed.status='completed'
		  )`, id, SourceMediathek)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return ErrAlreadyQueued
		}
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrJobNotRedownloadable
	}
	return nil
}

func (s *Store) ReorderPendingJobs(ctx context.Context, jobIDs []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for position, id := range jobIDs {
		if _, err := tx.ExecContext(ctx,
			`UPDATE jobs SET queue_position=? WHERE id=? AND status='pending'`,
			position+1, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) CompleteJob(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status='completed', completed_at=? WHERE id=?`, time.Now().Unix(), id)
	return err
}

// RequeueJob marks a job pending again after a transient error,
// clearing started_at, incrementing attempts, recording last_error.
func (s *Store) RequeueJob(ctx context.Context, id int64, lastErr string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status='pending', attempts=attempts+1, last_error=?, started_at=NULL WHERE id=?`,
		lastErr, id)
	return err
}

// RequeueJobNoAttempt marks a job pending again WITHOUT incrementing
// attempts. Used for provider-side back-pressure (connection limit) where
// we don't want to burn a retry slot on something that's not the job's fault.
func (s *Store) RequeueJobNoAttempt(ctx context.Context, id int64, lastErr string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status='pending', last_error=?, started_at=NULL WHERE id=?`,
		lastErr, id)
	return err
}

// RequeueInterruptedJobs restores active jobs after a worker restart without
// consuming retry attempts or discarding their saved download progress.
func (s *Store) RequeueInterruptedJobs(ctx context.Context) (int, error) {
	return s.requeueInterruptedJobs(ctx, "")
}

func (s *Store) RequeueInterruptedJobsForSource(ctx context.Context, source string) (int, error) {
	if !validJobSource(source) {
		return 0, fmt.Errorf("unsupported job source %q", source)
	}
	return s.requeueInterruptedJobs(ctx, source)
}

func (s *Store) requeueInterruptedJobs(ctx context.Context, source string) (int, error) {
	query := `
		UPDATE jobs
		SET status='pending', started_at=NULL, last_error='interrupted by worker restart',
		    phase_started_at=NULL
		WHERE status='active'`
	args := []any{}
	if source != "" {
		query += ` AND source=?`
		args = append(args, source)
	}
	result, err := s.db.ExecContext(ctx, `
	`+query, args...)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	return int(count), err
}

func (s *Store) FailJob(ctx context.Context, id int64, lastErr string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status='failed', attempts=attempts+1, last_error=?, completed_at=? WHERE id=?`,
		lastErr, time.Now().Unix(), id)
	return err
}

// CancelJob flips an in-flight job to status='cancelled'. The worker's
// per-job poller detects this and aborts the download.
func (s *Store) CancelJob(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status='cancelled', completed_at=? WHERE id=?`,
		time.Now().Unix(), id)
	return err
}

// DeleteJob removes a job row entirely. Use for pending/failed/completed/
// cancelled rows the user wants out of the queue view.
func (s *Store) DeleteJob(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id=?`, id)
	return err
}

// GetJobStatus returns the current status of a job, or "" if it doesn't
// exist (e.g. the user deleted it while it was active).
func (s *Store) GetJobStatus(ctx context.Context, id int64) (string, error) {
	var status string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM jobs WHERE id=?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return status, err
}

func (s *Store) RetryFailedJob(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status='pending', attempts=0, last_error=NULL, started_at=NULL, completed_at=NULL WHERE id=?`,
		id)
	return err
}

// RetryJob requeues a failed or cancelled job. Cancelled jobs are terminal
// only until the user explicitly chooses to retry them.
func (s *Store) RetryJob(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE jobs
		 SET status='pending', attempts=0, progress_bytes=0,
		     overwrite_allowed=CASE
		       WHEN source='mediathek' AND last_error LIKE 'destination already exists:%' THEN 1
		       ELSE overwrite_allowed
		     END,
		     last_error=NULL,
		     started_at=NULL, completed_at=NULL
		 WHERE id=? AND status IN ('failed','cancelled')`,
		id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return errors.New("job is not failed or cancelled")
	}
	return nil
}

// RetryAllFailedJobs flips every failed job back to pending and resets its
// attempt counter. Returns the number of rows updated.
func (s *Store) RetryAllFailedJobs(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status='pending', attempts=0, last_error=NULL, started_at=NULL, completed_at=NULL WHERE status='failed'`)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func (s *Store) ListJobs(ctx context.Context, statuses ...string) ([]JobRow, error) {
	if len(statuses) == 0 {
		statuses = []string{"pending", "active", "completed", "failed", "cancelled"}
	}
	q := `SELECT id,source,kind,source_id,content_type,status,COALESCE(dest_path,''),
	             progress_bytes,COALESCE(total_bytes,0),attempts,COALESCE(last_error,''),
	             created_at,started_at,completed_at,
	             COALESCE(series_id,0),COALESCE(season_number,0),COALESCE(episode_number,0),
	             queue_position,COALESCE(phase,'queued'),phase_started_at,overwrite_allowed!=0
	      FROM jobs WHERE status IN (`
	args := make([]any, 0, len(statuses))
	for i, s := range statuses {
		if i > 0 {
			q += ","
		}
		q += "?"
		args = append(args, s)
	}
	q += `) ORDER BY
	        CASE status WHEN 'active' THEN 0 WHEN 'pending' THEN 1
	                    WHEN 'failed' THEN 2 WHEN 'completed' THEN 3 ELSE 4 END,
	        CASE WHEN queue_position > 0 THEN queue_position ELSE created_at END,
	        created_at, id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobRow
	for rows.Next() {
		var j JobRow
		if err := rows.Scan(&j.ID, &j.Source, &j.Kind, &j.SourceID, &j.ContentType, &j.Status, &j.DestPath,
			&j.ProgressBytes, &j.TotalBytes, &j.Attempts, &j.LastError,
			&j.CreatedAt, &j.StartedAt, &j.CompletedAt,
			&j.SeriesID, &j.SeasonNumber, &j.EpisodeNumber,
			&j.QueuePosition, &j.Phase, &j.PhaseStartedAt, &j.OverwriteAllowed); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// GetQueuedJobStatus returns the status of a pending or active job
// for the given source. An empty status means that no such job exists.
func (s *Store) GetQueuedJobStatus(ctx context.Context, kind string, sourceID int) (string, error) {
	var status string

	err := s.db.QueryRowContext(ctx, `
        SELECT status
        FROM jobs
        WHERE kind = ?
          AND source_id = ?
          AND status IN ('pending', 'active')
        ORDER BY CASE status WHEN 'active' THEN 0 ELSE 1 END
        LIMIT 1
    `, kind, sourceID).Scan(&status)

	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}

	return status, err
}

// RemoveQueuedJobBySource cancels a pending or active job for the given source.
// Pending jobs are also marked cancelled so that a worker cannot claim them.
func (s *Store) RemoveQueuedJobBySource(ctx context.Context, kind string, sourceID int) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	var status string

	err = tx.QueryRowContext(ctx, `
        SELECT status
        FROM jobs
        WHERE kind = ?
          AND source_id = ?
          AND status IN ('pending', 'active')
        LIMIT 1
    `, kind, sourceID).Scan(&status)

	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}

	_, err = tx.ExecContext(ctx, `
        UPDATE jobs
        SET status = 'cancelled',
            completed_at = ?
        WHERE kind = ?
          AND source_id = ?
          AND status IN ('pending', 'active')
    `, time.Now().Unix(), kind, sourceID)
	if err != nil {
		return "", err
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}

	return status, nil
}

// RemoveQueuedEpisodeJobsForSeries cancels every pending or active episode job
// belonging to a series. It is based on the episode cache, not on stored season
// objects, so partially cached or cached-out series data is handled correctly.
func (s *Store) RemoveQueuedEpisodeJobsForSeries(ctx context.Context, seriesID int) (int, error) {
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM jobs
		WHERE kind='episode'
		  AND (
		      series_id=? OR
		      source_id IN (SELECT episode_id FROM episodes WHERE series_id=?)
		  )`,
		seriesID, seriesID)
	if err != nil {
		return 0, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(affected), nil
}

// RemoveQueuedEpisodeJobsForSeason cancels every pending or active episode job
// belonging to one season of a series.
func (s *Store) RemoveQueuedEpisodeJobsForSeason(ctx context.Context, seriesID, seasonNumber int) (int, error) {
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM jobs
		WHERE kind='episode'
		  AND (
		      (series_id=? AND season_number=?)
		      OR
		      source_id IN (
		          SELECT episode_id
		          FROM episodes
		          WHERE series_id=? AND season_number=?
		      )
		  )`,
		seriesID, seasonNumber, seriesID, seasonNumber)
	if err != nil {
		return 0, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(affected), nil
}

func (s *Store) RemoveMediathekEpisodeJobs(ctx context.Context, seriesTitle string, seasonNumber *int) (int, error) {
	seriesTitle = strings.TrimSpace(seriesTitle)
	if seriesTitle == "" {
		return 0, fmt.Errorf("series title is required")
	}
	condition := `
		source=? AND kind='episode' AND status IN ('pending','active')
		AND source_id IN (
		    SELECT id FROM mediathek_items
		    WHERE content_type='series_episode'
		      AND (series_title=? COLLATE NOCASE OR topic=? COLLATE NOCASE)`
	args := []any{SourceMediathek, seriesTitle, seriesTitle}
	if seasonNumber != nil {
		if *seasonNumber < 0 {
			return 0, fmt.Errorf("season number must be non-negative")
		}
		condition += ` AND COALESCE(season_number,0)=?`
		args = append(args, *seasonNumber)
	}
	condition += `)`
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	activeArgs := append([]any{"active"}, args...)
	activeResult, err := tx.ExecContext(ctx,
		`UPDATE jobs SET status='cancelled',last_error='removed from Mediathek queue',queue_position=0
		 WHERE status=? AND `+condition, activeArgs...)
	if err != nil {
		return 0, err
	}
	activeCount, err := activeResult.RowsAffected()
	if err != nil {
		return 0, err
	}
	pendingArgs := append([]any{"pending"}, args...)
	pendingResult, err := tx.ExecContext(ctx,
		`DELETE FROM jobs WHERE status=? AND `+condition, pendingArgs...)
	if err != nil {
		return 0, err
	}
	pendingCount, err := pendingResult.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(activeCount + pendingCount), nil
}

func (s *Store) DeleteCompletedJobs(ctx context.Context) (int, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE status='completed'`)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(affected), nil
}
