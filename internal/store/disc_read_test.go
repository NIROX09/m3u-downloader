package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestDiscReadStateIsPersistentAndRetryable(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	const key = "E:1234:TEST_DISC"
	started, err := st.BeginDiscRead(ctx, key, "E:", "TEST_DISC")
	if err != nil || !started {
		t.Fatalf("BeginDiscRead started=%t err=%v", started, err)
	}
	started, err = st.BeginDiscRead(ctx, key, "E:", "TEST_DISC")
	if err != nil || started {
		t.Fatalf("duplicate BeginDiscRead started=%t err=%v", started, err)
	}
	if err := st.UpdateDiscReadProgress(ctx, key, "dvd", 50, 100); err != nil {
		t.Fatal(err)
	}
	if err := st.FailDiscRead(ctx, key, "temporary read failure"); err != nil {
		t.Fatal(err)
	}
	started, err = st.BeginDiscRead(ctx, key, "E:", "TEST_DISC")
	if err != nil || !started {
		t.Fatalf("retry BeginDiscRead started=%t err=%v", started, err)
	}
	if err := st.CompleteDiscRead(ctx, key, "dvd"); err != nil {
		t.Fatal(err)
	}
	started, err = st.BeginDiscRead(ctx, key, "E:", "TEST_DISC")
	if err != nil || started {
		t.Fatalf("completed BeginDiscRead started=%t err=%v", started, err)
	}
	jobs, err := st.ListDiscReadJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Status != "staged" || jobs[0].MediaType != "dvd" {
		t.Fatalf("disc read job = %+v", jobs)
	}
}

func TestRecoverInterruptedDiscReads(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if started, err := st.BeginDiscRead(ctx, "E:abcd:DISC", "E:", "DISC"); err != nil || !started {
		t.Fatalf("BeginDiscRead started=%t err=%v", started, err)
	}
	recovered, err := st.RecoverInterruptedDiscReads(ctx)
	if err != nil || recovered != 1 {
		t.Fatalf("recovered=%d err=%v", recovered, err)
	}
	if err := st.UpdateDiscReadProgress(ctx, "E:abcd:DISC", "dvd", 1, 2); !errors.Is(err, ErrDiscReadNotActive) {
		t.Fatalf("UpdateDiscReadProgress error=%v, want ErrDiscReadNotActive", err)
	}
}

func TestStopDiscReadsStopsActiveReadsAndRereadRequests(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	const key = "E:stoppable:DISC"
	if started, err := st.BeginDiscRead(ctx, key, "E:", "DISC"); err != nil || !started {
		t.Fatalf("BeginDiscRead started=%t err=%v", started, err)
	}
	if _, err := st.QueueDiscReread(ctx, "E:", "E:pending:DISC", "DISC"); err != nil {
		t.Fatal(err)
	}
	stoppedReads, stoppedRequests, err := st.StopDiscReads(ctx)
	if err != nil || stoppedReads != 1 || stoppedRequests != 1 {
		t.Fatalf("StopDiscReads reads=%d requests=%d err=%v", stoppedReads, stoppedRequests, err)
	}
	jobs, err := st.ListDiscReadJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Status != "failed" || jobs[0].Phase != "stopped" {
		t.Fatalf("stopped disc read = %+v", jobs)
	}
	if err := st.UpdateDiscReadProgress(ctx, key, "bluray", 1, 2); !errors.Is(err, ErrDiscReadStopped) {
		t.Fatalf("UpdateDiscReadProgress error=%v, want ErrDiscReadStopped", err)
	}
	if active, err := st.HasActiveDiscReread(ctx, "E:"); err != nil || active {
		t.Fatalf("stopped reread is active=%t err=%v", active, err)
	}
	if err := st.CompleteDiscRead(ctx, key, "bluray"); !errors.Is(err, ErrDiscReadNotActive) {
		t.Fatalf("CompleteDiscRead error=%v, want ErrDiscReadNotActive", err)
	}
}

func TestDiscRereadRequestCanBeClaimedRecoveredAndCompleted(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	id, err := st.QueueDiscReread(ctx, "E:", "E:1234:DISC", "DISC")
	if err != nil {
		t.Fatal(err)
	}
	if active, err := st.HasActiveDiscReread(ctx, "E:"); err != nil || !active {
		t.Fatalf("queued request active=%t err=%v", active, err)
	}
	if _, err := st.QueueDiscReread(ctx, "E:", "E:1234:DISC", "DISC"); !errors.Is(err, ErrDiscRereadAlreadyQueued) {
		t.Fatalf("duplicate queue error=%v, want ErrDiscRereadAlreadyQueued", err)
	}
	request, err := st.ClaimDiscReread(ctx, "E:")
	if err != nil || request == nil || request.ID != id ||
		request.ExpectedMediaID != "E:1234:DISC" || request.VolumeName != "DISC" {
		t.Fatalf("claimed request=%+v err=%v", request, err)
	}
	if recovered, err := st.RecoverInterruptedDiscRereads(ctx); err != nil || recovered != 1 {
		t.Fatalf("recovered requests=%d err=%v", recovered, err)
	}
	request, err = st.ClaimDiscReread(ctx, "E:")
	if err != nil || request == nil || request.ID != id {
		t.Fatalf("reclaimed request=%+v err=%v", request, err)
	}
	if err := st.CompleteDiscReread(ctx, id); err != nil {
		t.Fatal(err)
	}
	if active, err := st.HasActiveDiscReread(ctx, "E:"); err != nil || active {
		t.Fatalf("completed request active=%t err=%v", active, err)
	}
}

func TestClearDiscHistoryPreservesOpenJobsAndReadDeduplication(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}

	defer st.Close()

	const completedKey = "E:completed:DISC"
	if started, err := st.BeginDiscRead(ctx, completedKey, "E:", "DISC"); err != nil || !started {
		t.Fatalf("BeginDiscRead started=%t err=%v", started, err)
	}
	if err := st.CompleteDiscRead(ctx, completedKey, "dvd"); err != nil {
		t.Fatal(err)
	}
	completedID, err := st.CreateDiscJob(ctx, NewDiscJob{
		DiscKey: completedKey, MediaType: "dvd", Mode: "batch",
		ItemType: "movie", Title: "Completed", SourcePath: filepath.Join(t.TempDir(), "completed.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `UPDATE disc_jobs SET status='completed',phase='completed' WHERE id=?`, completedID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDiscJob(ctx, NewDiscJob{
		DiscKey: "E:pending:DISC", MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", Title: "Pending", SourcePath: filepath.Join(t.TempDir(), "pending.mkv"),
	}); err != nil {
		t.Fatal(err)
	}

	deleted, err := st.ClearDiscHistory(ctx)
	if err != nil || deleted != 1 {
		t.Fatalf("ClearDiscHistory deleted=%d err=%v", deleted, err)
	}
	jobs, err := st.ListDiscJobs(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Status != "pending" {
		t.Fatalf("remaining jobs=%+v err=%v", jobs, err)
	}
	exists, err := st.DiscKeyExists(ctx, completedKey)
	if err != nil || !exists {
		t.Fatalf("completed disc identity exists=%t err=%v", exists, err)
	}
}

func TestDeleteCompletedDiscJob(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	completedID, err := st.CreateDiscJob(ctx, NewDiscJob{
		DiscKey: "completed-disc", MediaType: "dvd", Mode: "batch",
		ItemType: "movie", Title: "Completed", SourcePath: filepath.Join(t.TempDir(), "completed.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx,
		`UPDATE disc_jobs SET status='completed',phase='completed' WHERE id=?`, completedID); err != nil {
		t.Fatal(err)
	}
	pendingID, err := st.CreateDiscJob(ctx, NewDiscJob{
		DiscKey: "pending-disc", MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", Title: "Pending", SourcePath: filepath.Join(t.TempDir(), "pending.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := st.DeleteCompletedDiscJob(ctx, completedID); err != nil {
		t.Fatalf("delete completed job: %v", err)
	}
	if err := st.DeleteCompletedDiscJob(ctx, pendingID); !errors.Is(err, ErrDiscJobNotDeletable) {
		t.Fatalf("delete pending job error = %v, want %v", err, ErrDiscJobNotDeletable)
	}
	if err := st.DeleteCompletedDiscJob(ctx, completedID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("delete missing job error = %v, want sql.ErrNoRows", err)
	}
	if err := st.DeleteCompletedDiscJob(ctx, 0); err == nil {
		t.Fatal("expected invalid job id to fail")
	}

	jobs, err := st.ListDiscJobs(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].ID != pendingID {
		t.Fatalf("remaining jobs=%+v err=%v", jobs, err)
	}
}
