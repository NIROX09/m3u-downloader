package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestExcludedDiscJobsArePersistedButNeverClaimed(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	excludedID, err := st.CreateDiscJob(ctx, NewDiscJob{
		DiscKey: "test-disc", MediaType: "bluray", Mode: "batch",
		ItemType: "unknown", SourcePath: filepath.Join(t.TempDir(), "extra.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MapDiscJob(ctx, excludedID, DiscJobMapping{
		ItemType: "unknown", Excluded: true,
	}); err != nil {
		t.Fatal(err)
	}

	transferID, err := st.CreateDiscJob(ctx, NewDiscJob{
		DiscKey: "test-disc", MediaType: "bluray", Mode: "batch",
		ItemType: "unknown", SourcePath: filepath.Join(t.TempDir(), "movie.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MapDiscJob(ctx, transferID, DiscJobMapping{
		ItemType: "movie", Title: "Test Movie", DestPath: filepath.Join(t.TempDir(), "Test Movie.mkv"),
	}); err != nil {
		t.Fatal(err)
	}

	claimed, err := st.ClaimNextDiscJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimed.ID != transferID {
		t.Fatalf("claimed job = %+v; want transferable job %d", claimed, transferID)
	}
	excluded, err := st.GetDiscJob(ctx, excludedID)
	if err != nil {
		t.Fatal(err)
	}
	if !excluded.Excluded || excluded.Status != "pending" {
		t.Fatalf("excluded job state = (excluded=%t, status=%s)", excluded.Excluded, excluded.Status)
	}
}
