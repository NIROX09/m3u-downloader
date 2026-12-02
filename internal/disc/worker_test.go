package disc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Thiritin/m3u-downloader/internal/store"
)

func TestWorkerProcessesMappedJobAndCleansStaging(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	tempDir := t.TempDir()
	source := filepath.Join(tempDir, "title.mkv")
	if err := os.WriteFile(source, []byte("staged source"), 0o600); err != nil {
		t.Fatal(err)
	}
	moviesDir := filepath.Join(tempDir, "Movies")
	if err := os.MkdirAll(moviesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(moviesDir, "Test Movie (2024)", "Test Movie (2024).mkv")
	manifestPath := filepath.Join(tempDir, DiscManifestFilename)
	if err := WriteDiscManifest(manifestPath, DiscManifest{
		Version: 1, DiscKey: "test-disc", MediaType: "dvd",
		Files: []DiscManifestFile{{
			OriginalFilename: "title.mkv", OriginalTitle: "Original title",
			StagedFilename: filepath.Base(source), SizeBytes: int64(len("staged source")),
			CurrentLocation: source, TransferStatus: "staged",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "test-disc", MediaType: "dvd", Mode: "batch",
		ItemType: "movie", Title: "Test Movie", Year: 2024,
		ManifestPath: manifestPath, SourcePath: source, DestPath: destination,
		TotalBytes: int64(len("staged source")),
	})
	if err != nil {
		t.Fatal(err)
	}

	worker := &Worker{
		Store: st, MoviesDir: moviesDir,
	}
	if err := worker.ProcessOne(ctx); err != nil {
		t.Fatal(err)
	}

	job, err := st.GetDiscJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "completed" || job.Phase != "completed" || job.ProgressBytes != job.TotalBytes {
		t.Fatalf("completed job = %+v", job)
	}
	output, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(output) != "staged source" {
		t.Fatalf("destination content = %q", output)
	}
	manifest, err := ReadDiscManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Files) != 1 || manifest.Files[0].CurrentLocation != destination ||
		manifest.Files[0].TransferStatus != "transferred" ||
		manifest.Files[0].Mapping.ItemType != "movie" {
		t.Fatalf("transferred manifest = %+v", manifest.Files)
	}
	for _, path := range []string{source, source + ".processed.mkv"} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("staging file %q still exists or stat failed: %v", path, err)
		}
	}
}

func TestWorkerRejectsDestinationOutsideLibrary(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	tempDir := t.TempDir()
	source := filepath.Join(tempDir, "title.mkv")
	if err := os.WriteFile(source, []byte("staged source"), 0o600); err != nil {
		t.Fatal(err)
	}
	moviesDir := filepath.Join(tempDir, "Movies")
	if err := os.MkdirAll(moviesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "bad-path", MediaType: "dvd", Mode: "batch",
		ItemType: "movie", Title: "Test Movie",
		SourcePath: source, DestPath: filepath.Join(tempDir, "outside.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}

	worker := &Worker{
		Store: st, MoviesDir: moviesDir,
	}
	if err := worker.ProcessOne(ctx); err == nil {
		t.Fatal("ProcessOne unexpectedly accepted a destination outside the library root")
	}
	job, err := st.GetDiscJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "failed" {
		t.Fatalf("job status=%q", job.Status)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("staged source was not preserved: %v", err)
	}
}

func TestWorkerRecoversCompletedTransferBeforeDatabaseCommit(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}

	defer st.Close()

	tempDir := t.TempDir()
	source := filepath.Join(tempDir, "title.mkv")
	if err := os.WriteFile(source, []byte("staged source"), 0o600); err != nil {
		t.Fatal(err)
	}
	moviesDir := filepath.Join(tempDir, "Movies")
	if err := os.MkdirAll(moviesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(moviesDir, "Test Movie (2024)", "Test Movie (2024).mkv")
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("staged source"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "recovery", MediaType: "dvd", Mode: "quick",
		ItemType: "movie", Title: "Test Movie", Year: 2024,
		SourcePath: source, DestPath: destination,
	})
	if err != nil {
		t.Fatal(err)
	}

	worker := &Worker{Store: st, MoviesDir: moviesDir}
	if err := worker.ProcessOne(ctx); err != nil {
		t.Fatal(err)
	}
	job, err := st.GetDiscJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "completed" {
		t.Fatalf("recovered job status = %q, want completed", job.Status)
	}
	for _, path := range []string{source} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("recovered staging file %q still exists or stat failed: %v", path, err)
		}
	}
}

func TestWorkerPreservesStagingWhenCancelled(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	tempDir := t.TempDir()
	source := filepath.Join(tempDir, "title.mkv")
	if err := os.WriteFile(source, []byte("staged source"), 0o600); err != nil {
		t.Fatal(err)
	}
	moviesDir := filepath.Join(tempDir, "Movies")
	if err := os.MkdirAll(moviesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "cancelled", MediaType: "dvd", Mode: "quick",
		ItemType: "movie", Title: "Test Movie",
		SourcePath: source, DestPath: filepath.Join(moviesDir, "Test Movie.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}
	worker := &Worker{
		Store: st, MoviesDir: moviesDir,
		DestinationCheck: func(string) error {
			if err := st.CancelDiscJob(ctx, id); err != nil {
				t.Fatal(err)
			}
			return errors.New("processing cancelled")
		},
	}
	if err := worker.ProcessOne(ctx); err != nil {
		t.Fatal(err)
	}
	job, err := st.GetDiscJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "cancelled" {
		t.Fatalf("cancelled job status = %q", job.Status)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("staged source was removed after cancellation: %v", err)
	}
}
