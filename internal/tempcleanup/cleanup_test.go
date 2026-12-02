package tempcleanup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/store"
)

func TestClearNowProtectsQueuedDownloadsAndActiveDiscReads(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	root := t.TempDir()
	finalRoot := t.TempDir()
	protectedFile := filepath.Join(root, "queued.mkv.processing")
	destination := filepath.Join(finalRoot, "queued.mkv")
	removableFile := filepath.Join(root, "orphan.mkv")
	for _, path := range []string{protectedFile, removableFile} {
		if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.EnqueueJob(ctx, "vod", 19, destination); err != nil {
		t.Fatal(err)
	}

	reading := filepath.Join(root, ".reading-disc")
	if err := os.Mkdir(reading, 0o700); err != nil {
		t.Fatal(err)
	}
	readingFile := filepath.Join(reading, "partial.mkv")
	if err := os.WriteFile(readingFile, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}

	cleaner := &Cleaner{
		Store: st, Roots: map[Category]string{Movies: root},
		FinalRoots: map[Category]string{Movies: finalRoot},
	}
	result, err := cleaner.ClearNow(ctx, Movies)
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed != 1 || result.Skipped != 1 {
		t.Fatalf("cleanup result = %+v; want one removed and one protected", result)
	}
	for _, path := range []string{protectedFile, readingFile} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("protected file %q is unavailable: %v", path, err)
		}
	}
	if _, err := os.Stat(removableFile); !os.IsNotExist(err) {
		t.Errorf("orphan file still exists (stat error %v)", err)
	}
}

func TestDiscCleanupRetainsManifestsForCompletedTransfers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	root := t.TempDir()
	discDir := filepath.Join(root, "Example-staged-1")
	if err := os.Mkdir(discDir, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(discDir, "Example_t00.mkv")
	manifest := filepath.Join(discDir, "disc-manifest.json")
	for _, path := range []string{source, manifest} {
		if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	jobID, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "cleanup-disc", MediaType: "dvd", Mode: "batch",
		ItemType: "movie", Title: "Example", ManifestPath: manifest,
		SourcePath: source, DestPath: filepath.Join(t.TempDir(), "Example.mkv"),
		TotalBytes: int64(len("content")),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx,
		`UPDATE disc_jobs SET status='completed',phase='completed' WHERE id=?`, jobID); err != nil {
		t.Fatal(err)
	}

	cleaner := &Cleaner{Store: st, Roots: map[Category]string{Discs: root}}
	result, err := cleaner.ClearNow(ctx, Discs)
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed != 1 || result.Skipped != 1 {
		t.Fatalf("cleanup result = %+v; want media removed and manifest protected", result)
	}
	if _, err := os.Stat(manifest); err != nil {
		t.Fatalf("disc manifest was removed: %v", err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("staged media remains or stat failed: %v", err)
	}
}

func TestSweepExpiredUsesConfiguredAge(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetTempCleanupRetentionHours(ctx, 24); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	oldFile := filepath.Join(root, "old.mkv")
	newFile := filepath.Join(root, "new.mkv")
	for _, path := range []string{oldFile, newFile} {
		if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if err := os.Chtimes(oldFile, now.Add(-48*time.Hour), now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	cleaner := &Cleaner{Store: st, Roots: map[Category]string{Movies: root}}
	results, err := cleaner.SweepExpired(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := results[Movies].Removed; got != 1 {
		t.Fatalf("removed old files = %d; want 1", got)
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Errorf("new file was removed: %v", err)
	}
}
