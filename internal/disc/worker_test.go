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
	id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "test-disc", MediaType: "dvd", Mode: "batch",
		ItemType: "movie", Title: "Test Movie", Year: 2024,
		SourcePath: source, DestPath: destination, TotalBytes: int64(len("staged source")),
	})
	if err != nil {
		t.Fatal(err)
	}

	worker := &Worker{
		Store: st, MoviesDir: moviesDir,
		Processor: ProcessorFunc(func(ctx context.Context, _, output string) error {
			return os.WriteFile(output, []byte("processed output"), 0o600)
		}),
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
	if string(output) != "processed output" {
		t.Fatalf("destination content = %q", output)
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

	processed := false
	worker := &Worker{
		Store: st, MoviesDir: moviesDir,
		Processor: ProcessorFunc(func(context.Context, string, string) error {
			processed = true
			return nil
		}),
	}
	if err := worker.ProcessOne(ctx); err == nil {
		t.Fatal("ProcessOne unexpectedly accepted a destination outside the library root")
	}
	job, err := st.GetDiscJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "failed" || processed {
		t.Fatalf("job status=%q processor called=%t", job.Status, processed)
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
	processed := source + ".processed.mkv"
	if err := os.WriteFile(processed, []byte("processed output"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("processed output"), 0o600); err != nil {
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

	worker := &Worker{
		Store: st, MoviesDir: moviesDir,
		Processor: ProcessorFunc(func(context.Context, string, string) error {
			t.Fatal("processor should not run when a complete remux already exists")
			return nil
		}),
	}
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
	for _, path := range []string{source, processed} {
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
		Processor: ProcessorFunc(func(context.Context, string, string) error {
			if err := st.CancelDiscJob(ctx, id); err != nil {
				t.Fatal(err)
			}
			return errors.New("processing cancelled")
		}),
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
