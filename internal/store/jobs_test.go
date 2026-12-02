package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestEnqueueAndClaim(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	id, err := s.EnqueueJob(ctx, "vod", 100, "/m/Foo (2020)/Foo (2020).mkv")
	if err != nil {
		t.Fatal(err)
	}
	if id <= 0 {
		t.Errorf("id = %d", id)
	}

	got, err := s.ClaimNext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("ClaimNext returned nil on a non-empty queue")
	}
	if got.Status != "active" {
		t.Errorf("status = %q, want active", got.Status)
	}

	again, err := s.ClaimNext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again != nil {
		t.Errorf("expected nil on empty pending: %+v", again)
	}
}

func TestEnqueueDuplicateBlocked(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if _, err := s.EnqueueJob(ctx, "vod", 100, "/m/x.mkv"); err != nil {
		t.Fatal(err)
	}
	_, err := s.EnqueueJob(ctx, "vod", 100, "/m/x.mkv")
	if err == nil {
		t.Fatal("expected duplicate enqueue to fail (unique active index)")
	}
	if !errors.Is(err, ErrAlreadyQueued) {
		t.Errorf("expected ErrAlreadyQueued, got %v", err)
	}
}

func TestSourceQueueAllowsDistinctIDsAndClaimsBySource(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	if _, err := s.EnqueueJob(ctx, "vod", 100, "/iptv/movie.mkv"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueSourceJob(ctx, SourceMediathek, "vod", 100, "movie", "/mediathek/movie.mkv"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueSourceJob(ctx, SourceMediathek, "vod", 100, "movie", "/duplicate.mkv"); !errors.Is(err, ErrAlreadyQueued) {
		t.Fatalf("duplicate mediathek job error = %v, want ErrAlreadyQueued", err)
	}

	mediathekJob, err := s.ClaimNextForSource(ctx, SourceMediathek)
	if err != nil {
		t.Fatal(err)
	}
	if mediathekJob == nil || mediathekJob.Source != SourceMediathek || mediathekJob.ContentType != "movie" {
		t.Fatalf("Mediathek claim = %+v", mediathekJob)
	}
	iptvJob, err := s.ClaimNextForSource(ctx, SourceIPTV)
	if err != nil {
		t.Fatal(err)
	}
	if iptvJob == nil || iptvJob.Source != SourceIPTV || iptvJob.ContentType != "movie" {
		t.Fatalf("IPTV claim = %+v", iptvJob)
	}
}

func TestClaimNextForSourceRejectsUnknownSource(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.ClaimNextForSource(context.Background(), "other"); err == nil {
		t.Fatal("unsupported source was accepted")
	}
}

func TestRequeueInterruptedJobsForSourceIsIsolated(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	iptvID, err := s.EnqueueJob(ctx, "vod", 100, "/iptv.mkv")
	if err != nil {
		t.Fatal(err)
	}
	mediathekID, err := s.EnqueueSourceJob(ctx, SourceMediathek, "vod", 100, "movie", "/mediathek.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNextForSource(ctx, SourceIPTV); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNextForSource(ctx, SourceMediathek); err != nil {
		t.Fatal(err)
	}

	if count, err := s.RequeueInterruptedJobsForSource(ctx, SourceMediathek); err != nil || count != 1 {
		t.Fatalf("requeued count = %d, err = %v; want 1 interrupted Mediathek job", count, err)
	}
	iptvStatus, err := s.GetJobStatus(ctx, iptvID)
	if err != nil {
		t.Fatal(err)
	}
	mediathekStatus, err := s.GetJobStatus(ctx, mediathekID)
	if err != nil {
		t.Fatal(err)
	}
	if iptvStatus != "active" || mediathekStatus != "pending" {
		t.Fatalf("statuses after source recovery: IPTV=%q Mediathek=%q", iptvStatus, mediathekStatus)
	}
}

func TestCancelAndDeleteJob(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// Cancel an active job
	id, _ := s.EnqueueJob(ctx, "vod", 100, "/p")
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetJobStatus(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got != "cancelled" {
		t.Errorf("status = %q, want cancelled", got)
	}

	// Delete the cancelled row
	if err := s.DeleteJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetJobStatus(ctx, id)
	if got != "" {
		t.Errorf("after delete, status = %q, want empty", got)
	}

	// After delete the same source can be re-enqueued
	if _, err := s.EnqueueJob(ctx, "vod", 100, "/p2"); err != nil {
		t.Errorf("re-enqueue after delete: %v", err)
	}
}

func TestJobStatusBySource(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id1, _ := s.EnqueueJob(ctx, "vod", 100, "/p1")
	_, _ = s.EnqueueJob(ctx, "episode", 200, "/p2")
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	statuses, err := s.JobStatusBySource(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses[JobStatusKey("vod", 100)]; got != "active" {
		t.Errorf("vod:100 = %q, want active", got)
	}
	if got := statuses[JobStatusKey("episode", 200)]; got != "pending" {
		t.Errorf("episode:200 = %q, want pending", got)
	}
	// Completing a job should reflect in the map.
	if err := s.CompleteJob(ctx, id1); err != nil {
		t.Fatal(err)
	}
	statuses, _ = s.JobStatusBySource(ctx)
	if got := statuses[JobStatusKey("vod", 100)]; got != "completed" {
		t.Errorf("after complete, vod:100 = %q, want completed", got)
	}
}

func TestRequeueJobNoAttemptDoesNotIncrement(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id, _ := s.EnqueueJob(ctx, "vod", 100, "/p")
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.RequeueJobNoAttempt(ctx, id, "connection limit"); err != nil {
		t.Fatal(err)
	}
	var attempts int
	if err := s.DB().QueryRow(`SELECT attempts FROM jobs WHERE id=?`, id).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 {
		t.Errorf("attempts = %d, want 0 (no-attempt requeue should not increment)", attempts)
	}
}

func TestRequeueInterruptedJobsPreservesProgress(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id, err := s.EnqueueJob(ctx, "vod", 100, "/p")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateProgress(ctx, id, 123, 456); err != nil {
		t.Fatal(err)
	}
	if err := s.SetJobPhase(ctx, id, "download"); err != nil {
		t.Fatal(err)
	}

	requeued, err := s.RequeueInterruptedJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if requeued != 1 {
		t.Fatalf("requeued = %d, want 1", requeued)
	}

	var status, phase, lastError string
	var progress, total int64
	var attempts int
	var startedAt *int64
	err = s.DB().QueryRow(`
		SELECT status, phase, last_error, progress_bytes, total_bytes, attempts, started_at
		FROM jobs WHERE id=?`, id).Scan(
		&status, &phase, &lastError, &progress, &total, &attempts, &startedAt,
	)
	if err != nil {
		t.Fatal(err)
	}
	if status != "pending" || phase != "download" || progress != 123 ||
		total != 456 || attempts != 0 || startedAt != nil {
		t.Fatalf("recovered job state = status:%q phase:%q progress:%d/%d attempts:%d started:%v",
			status, phase, progress, total, attempts, startedAt)
	}
	if lastError != "interrupted by worker restart" {
		t.Errorf("last_error = %q", lastError)
	}
}

func TestRequeueClearsStartedAt(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id, _ := s.EnqueueJob(ctx, "vod", 100, "/p")
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.RequeueJob(ctx, id, "transient"); err != nil {
		t.Fatal(err)
	}
	var status string
	var startedAt *int64
	err := s.DB().QueryRow(`SELECT status, started_at FROM jobs WHERE id=?`, id).Scan(&status, &startedAt)
	if err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Errorf("status = %q", status)
	}
	if startedAt != nil {
		t.Errorf("started_at not cleared: %v", startedAt)
	}
}

func TestReorderPendingJobsAndSetPhase(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	first, _ := s.EnqueueJob(ctx, "vod", 100, "/first")
	second, _ := s.EnqueueJob(ctx, "vod", 101, "/second")

	if err := s.ReorderPendingJobs(ctx, []int64{second, first}); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimNext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if job == nil || job.ID != second {
		t.Fatalf("ClaimNext ID = %v, want %d", job, second)
	}
	if err := s.SetJobPhase(ctx, second, "remux"); err != nil {
		t.Fatal(err)
	}
	var phase string
	if err := s.DB().QueryRow(`SELECT phase FROM jobs WHERE id=?`, second).Scan(&phase); err != nil {
		t.Fatal(err)
	}
	if phase != "remux" {
		t.Fatalf("phase = %q, want remux", phase)
	}
}

func TestRemoveQueuedEpisodeJobsForSeriesAndSeason(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	if err := s.ReplaceSeasonsAndEpisodes(ctx, 100,
		[]SeasonRow{{SeriesID: 100, SeasonNumber: 1}, {SeriesID: 100, SeasonNumber: 2}},
		[]EpisodeRow{
			{EpisodeID: 1001, SeriesID: 100, SeasonNumber: 1, EpisodeNum: 1},
			{EpisodeID: 1002, SeriesID: 100, SeasonNumber: 2, EpisodeNum: 1},
			{EpisodeID: 2001, SeriesID: 200, SeasonNumber: 1, EpisodeNum: 1},
		},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueJob(ctx, "episode", 1001, "/series/100/s1e1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueJob(ctx, "episode", 1002, "/series/100/s2e1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueJob(ctx, "episode", 2001, "/series/200/s1e1"); err != nil {
		t.Fatal(err)
	}

	cancelled, err := s.RemoveQueuedEpisodeJobsForSeason(ctx, 100, 1)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled != 1 {
		t.Fatalf("season removed = %d, want 1", cancelled)
	}
	status, err := s.GetJobStatus(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if status != "" {
		t.Fatalf("season episode status = %q, want removed", status)
	}

	cancelled, err = s.RemoveQueuedEpisodeJobsForSeries(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled != 1 {
		t.Fatalf("series removed = %d, want 1", cancelled)
	}

	status, err = s.GetJobStatus(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Fatalf("other series status = %q, want pending", status)
	}
}

func TestEnqueueEpisodeJobStoresSeriesMetadata(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	id, err := s.EnqueueEpisodeJob(ctx, "/series/Show/Season 01/Show-S01E02.mkv", EpisodeRow{
		EpisodeID:    3002,
		SeriesID:     300,
		SeasonNumber: 1,
		EpisodeNum:   2,
	})
	if err != nil {
		t.Fatal(err)
	}

	jobs, err := s.ListJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}
	job := jobs[0]
	if job.ID != id || job.SeriesID != 300 || job.SeasonNumber != 1 || job.EpisodeNumber != 2 {
		t.Fatalf("episode metadata = %+v", job)
	}

	cancelled, err := s.RemoveQueuedEpisodeJobsForSeries(ctx, 300)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled != 1 {
		t.Fatalf("series removed = %d, want 1", cancelled)
	}

	jobs, err = s.ListJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("jobs after series removal = %+v", jobs)
	}
}

func TestRetryCancelledJob(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	id, err := s.EnqueueJob(ctx, "vod", 100, "/movies/Test/Test.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CancelJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.RetryJob(ctx, id); err != nil {
		t.Fatal(err)
	}

	status, err := s.GetJobStatus(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Fatalf("status = %q, want pending", status)
	}

	var progress int64
	var lastError sql.NullString
	var startedAt, completedAt *int64
	err = s.DB().QueryRow(`
		SELECT progress_bytes, last_error, started_at, completed_at
		FROM jobs WHERE id=?`, id).Scan(&progress, &lastError, &startedAt, &completedAt)
	if err != nil {
		t.Fatal(err)
	}
	if progress != 0 || lastError.Valid || startedAt != nil || completedAt != nil {
		t.Fatalf("retry reset incomplete: progress=%d error=%q started=%v completed=%v",
			progress, lastError.String, startedAt, completedAt)
	}
}

func TestMediathekRedownloadConfirmationAndDestinationRetry(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	completedID, err := s.EnqueueSourceJob(ctx, SourceMediathek, "episode", 801, "series_episode", "/series/Show - S01E01.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteJob(ctx, completedID); err != nil {
		t.Fatal(err)
	}
	failedID, err := s.EnqueueSourceJob(ctx, SourceMediathek, "episode", 801, "series_episode", "/series/Show - S01E01.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FailJob(ctx, failedID, "destination already exists: /series/Show - S01E01.mkv"); err != nil {
		t.Fatal(err)
	}
	completed, err := s.CompletedJobKeysBySource(ctx, SourceMediathek)
	if err != nil || !completed[JobStatusKey("episode", 801)] {
		t.Fatalf("completed job lookup = %v, err=%v", completed, err)
	}
	if err := s.RequestMediathekJobRedownload(ctx, failedID); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.ListJobs(ctx, "pending")
	if err != nil || len(jobs) != 1 || jobs[0].ID != failedID ||
		jobs[0].Phase != "awaiting_confirmation" || jobs[0].OverwriteAllowed {
		t.Fatalf("requested redownload jobs = %+v, err=%v", jobs, err)
	}
	if claimed, err := s.ClaimNextForSource(ctx, SourceMediathek); err != nil || claimed != nil {
		t.Fatalf("unconfirmed redownload claim = %+v, err=%v", claimed, err)
	}
	if err := s.ConfirmMediathekRedownload(ctx, failedID); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.ClaimNextForSource(ctx, SourceMediathek)
	if err != nil || claimed == nil || !claimed.OverwriteAllowed {
		t.Fatalf("confirmed redownload claim = %+v, err=%v", claimed, err)
	}

	retryID, err := s.EnqueueSourceJob(ctx, SourceMediathek, "vod", 802, "movie", "/movies/Film.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FailJob(ctx, retryID, "destination already exists: /movies/Film.mkv"); err != nil {
		t.Fatal(err)
	}
	if err := s.RetryJob(ctx, retryID); err != nil {
		t.Fatal(err)
	}
	retryJob, err := s.ClaimNextForSource(ctx, SourceMediathek)
	if err != nil || retryJob == nil || retryJob.ID != retryID || !retryJob.OverwriteAllowed {
		t.Fatalf("destination-conflict retry = %+v, err=%v", retryJob, err)
	}

	iptvID, err := s.EnqueueJob(ctx, "vod", 803, "/movies/IPTV.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FailJob(ctx, iptvID, "destination already exists: /movies/IPTV.mkv"); err != nil {
		t.Fatal(err)
	}
	if err := s.RetryJob(ctx, iptvID); err != nil {
		t.Fatal(err)
	}
	iptvJob, err := s.ClaimNextForSource(ctx, SourceIPTV)
	if err != nil || iptvJob == nil || iptvJob.OverwriteAllowed {
		t.Fatalf("IPTV conflict retry = %+v, err=%v", iptvJob, err)
	}
}

func TestMediathekJobPartPathsMigrateToPTSuffix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.EnqueueSourceJob(context.Background(), SourceMediathek, "episode", 901,
		"series_episode", `Y:\Show\Season 03\Show - S03E01 - pt1.mkv`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`UPDATE jobs SET dest_path=? WHERE id=?`,
		`Y:\Show\Season 03\Show - S03E01 - part1.mkv`, id); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	jobs, err := s.ListJobs(context.Background(), "pending")
	if err != nil || len(jobs) != 1 {
		t.Fatalf("migrated jobs = %+v, err=%v", jobs, err)
	}
	want := `Y:\Show\Season 03\Show - S03E01 - pt1.mkv`
	if jobs[0].DestPath != want {
		t.Fatalf("migrated destination = %q, want %q", jobs[0].DestPath, want)
	}
}

func TestFailJobAfterMaxAttempts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id, _ := s.EnqueueJob(ctx, "vod", 100, "/p")
	if _, err := s.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.FailJob(ctx, id, "boom"); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := s.DB().QueryRow(`SELECT status FROM jobs WHERE id=?`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Errorf("status = %q, want failed", status)
	}
	if _, err := s.EnqueueJob(ctx, "vod", 100, "/p"); err != nil {
		t.Errorf("re-enqueue after failure: %v", err)
	}
}

func TestRemoveMediathekEpisodeJobsAndDeleteCompletedJobs(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	items := []MediathekItemRow{
		{ExternalKey: "show-s1-pending", ContentType: "unknown", Title: "Episode 1"},
		{ExternalKey: "show-s1-completed", ContentType: "unknown", Title: "Episode 2"},
		{ExternalKey: "show-s2-pending", ContentType: "unknown", Title: "Episode 3"},
		{ExternalKey: "other-show-pending", ContentType: "unknown", Title: "Episode 4"},
	}
	if err := s.UpsertMediathekItems(ctx, items); err != nil {
		t.Fatal(err)
	}
	type queuedItem struct {
		key    string
		title  string
		season int
	}
	queued := []queuedItem{
		{key: "show-s1-pending", title: "Testserie", season: 1},
		{key: "show-s1-completed", title: "Testserie", season: 1},
		{key: "show-s2-pending", title: "Testserie", season: 2},
		{key: "other-show-pending", title: "Andere Serie", season: 1},
	}
	jobIDs := make(map[string]int64, len(queued))
	for index, item := range queued {
		stored, err := s.GetMediathekItemByExternalKey(ctx, item.key)
		if err != nil || stored == nil {
			t.Fatalf("load Mediathek item %q = %+v, err=%v", item.key, stored, err)
		}
		season, episode := item.season, index+1
		if err := s.SetMediathekMapping(ctx, stored.ID, "series_episode", item.title, &season, &episode); err != nil {
			t.Fatal(err)
		}
		jobID, err := s.EnqueueMediathekItem(ctx, stored.ID, "/series/"+item.key+".mkv")
		if err != nil {
			t.Fatal(err)
		}
		jobIDs[item.key] = jobID
	}
	if err := s.CompleteJob(ctx, jobIDs["show-s1-completed"]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE mediathek_items SET series_title='',topic='Testserie'
		WHERE external_key='show-s2-pending'`); err != nil {
		t.Fatal(err)
	}
	completedIPTVID, err := s.EnqueueJob(ctx, "vod", 987, "/movies/completed.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteJob(ctx, completedIPTVID); err != nil {
		t.Fatal(err)
	}

	season := 1
	removed, err := s.RemoveMediathekEpisodeJobs(ctx, " Testserie ", &season)
	if err != nil || removed != 1 {
		t.Fatalf("removed Mediathek season jobs = %d, err=%v; want 1", removed, err)
	}
	if status, err := s.GetJobStatus(ctx, jobIDs["show-s1-completed"]); err != nil || status != "completed" {
		t.Fatalf("completed season job status = %q, err=%v", status, err)
	}
	if status, err := s.GetJobStatus(ctx, jobIDs["show-s2-pending"]); err != nil || status != "pending" {
		t.Fatalf("other-season job status = %q, err=%v", status, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE jobs SET status='active' WHERE id=?`,
		jobIDs["show-s2-pending"]); err != nil {
		t.Fatal(err)
	}

	removed, err = s.RemoveMediathekEpisodeJobs(ctx, "Testserie", nil)
	if err != nil || removed != 1 {
		t.Fatalf("removed Mediathek series jobs = %d, err=%v; want 1", removed, err)
	}
	if status, err := s.GetJobStatus(ctx, jobIDs["show-s2-pending"]); err != nil || status != "cancelled" {
		t.Fatalf("active topic-matched job status = %q, err=%v; want cancelled", status, err)
	}
	if status, err := s.GetJobStatus(ctx, jobIDs["other-show-pending"]); err != nil || status != "pending" {
		t.Fatalf("other-series job status = %q, err=%v", status, err)
	}

	removed, err = s.DeleteCompletedJobs(ctx)
	if err != nil || removed != 2 {
		t.Fatalf("deleted completed jobs = %d, err=%v; want 2", removed, err)
	}
	for _, id := range []int64{jobIDs["show-s1-completed"], completedIPTVID} {
		if status, err := s.GetJobStatus(ctx, id); err != nil || status != "" {
			t.Fatalf("deleted completed job %d status = %q, err=%v", id, status, err)
		}
	}
}
