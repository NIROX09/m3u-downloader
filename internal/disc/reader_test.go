package disc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Thiritin/m3u-downloader/internal/store"
)

func TestUnavailableReaderReportsExplicitError(t *testing.T) {
	reader := UnavailableReader{}
	if _, err := reader.ListDrives(context.Background()); !errors.Is(err, ErrReaderUnavailable) {
		t.Fatalf("ListDrives error = %v, want ErrReaderUnavailable", err)
	}
}

func TestValidateMediaType(t *testing.T) {
	for _, value := range []string{"dvd", "bluray", "unknown"} {
		if err := ValidateMediaType(value); err != nil {
			t.Errorf("ValidateMediaType(%q): %v", value, err)
		}
	}
	if err := ValidateMediaType("cd"); err == nil {
		t.Fatal("ValidateMediaType(cd) should fail")
	}
}

type fakeReader struct {
	result    ReadResult
	readErr   error
	readCalls *int
}

func (r fakeReader) ListDrives(context.Context) ([]Drive, error) {
	return []Drive{{ID: "fake", Name: "Fake drive"}}, nil
}

func (r fakeReader) Inspect(context.Context, Drive) (ReadResult, error) {
	return r.result, r.readErr
}

func (r fakeReader) Read(_ context.Context, _ Drive, outputDir string, progress ProgressFunc) (ReadResult, error) {
	if r.readCalls != nil {
		*r.readCalls++
	}
	if r.readErr != nil {
		return ReadResult{}, r.readErr
	}
	for _, title := range r.result.Titles {
		path := filepath.Join(outputDir, title.StagedFile)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return ReadResult{}, err
		}
		if err := os.WriteFile(path, []byte("synthetic staged media"), 0o600); err != nil {
			return ReadResult{}, err
		}
		if progress != nil {
			if err := progress(22, 22); err != nil {
				return ReadResult{}, err
			}
		}
	}
	return r.result, nil
}

func TestIngestStagesMainTitleAndExtrasAtomically(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	staging := filepath.Join(t.TempDir(), "Discs")
	ingestor := Ingestor{
		Store: st, StagingDir: staging,
		Reader: fakeReader{result: ReadResult{
			MediaType: "dvd",
			Titles: []Title{
				{ID: "1", Name: "Feature", Kind: "movie", SizeBytes: 22, StagedFile: "feature.mkv"},
				{ID: "2", Name: "Extras", Kind: "extra", SizeBytes: 22, StagedFile: "extras/behind-scenes.mkv"},
			},
		}},
	}
	progressCalled := false
	ids, err := ingestor.Ingest(context.Background(), Drive{ID: "fake"}, "batch",
		func(got, total int64) error {
			progressCalled = got == total
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || !progressCalled {
		t.Fatalf("ingest ids=%v progressCalled=%t", ids, progressCalled)
	}

	jobs, err := st.ListDiscJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].DiscKey != jobs[1].DiscKey {
		t.Fatalf("staged jobs = %+v", jobs)
	}
	if jobs[0].ItemType != "movie" || jobs[1].ItemType != "extra" {
		t.Fatalf("title kinds = %q, %q", jobs[0].ItemType, jobs[1].ItemType)
	}
	for _, job := range jobs {
		info, err := os.Stat(job.SourcePath)
		if err != nil || info.Size() == 0 {
			t.Fatalf("staged source %q: info=%v err=%v", job.SourcePath, info, err)
		}
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name()[:7] != "staged-" {
		t.Fatalf("staging entries = %v, want one published disc folder", entries)
	}
}

func TestIngestReaderFailureLeavesNoJobsOrPartialDirectory(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	staging := filepath.Join(t.TempDir(), "Discs")
	ingestor := Ingestor{
		Store: st, StagingDir: staging,
		Reader: fakeReader{readErr: errors.New("synthetic read failure")},
	}
	if _, err := ingestor.Ingest(context.Background(), Drive{ID: "fake"}, "batch", nil); err == nil {
		t.Fatal("expected read failure")
	}
	jobs, err := st.ListDiscJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("jobs after failed read = %+v", jobs)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("inspection failure created staging directory: stat err = %v", err)
	}
}

func TestIngestRefusesReadWhenEstimateWouldViolateReserve(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	readCalls := 0
	staging := filepath.Join(t.TempDir(), "Discs")
	ingestor := Ingestor{
		Store: st, StagingDir: staging, MinFreeBytes: 60,
		Space: func(string) (StorageSpace, error) {
			return StorageSpace{FreeBytes: 100, TotalBytes: 100}, nil
		},
		Reader: fakeReader{
			readCalls: &readCalls,
			result: ReadResult{MediaType: "dvd", Titles: []Title{
				{ID: "1", Name: "Feature", Kind: "movie", SizeBytes: 50, StagedFile: "feature.mkv"},
			}},
		},
	}
	_, err = ingestor.Ingest(context.Background(), Drive{ID: "fake"}, "batch", nil)
	if !errors.Is(err, ErrInsufficientStagingSpace) {
		t.Fatalf("Ingest error = %v, want insufficient staging space", err)
	}
	if readCalls != 0 {
		t.Fatalf("reader Read called %d times before space preflight passed", readCalls)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("space preflight created staging directory: stat err = %v", err)
	}
}

func TestIngestStopsAndCleansUpWhenReserveIsCrossed(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	spaceChecks := 0
	staging := filepath.Join(t.TempDir(), "Discs")
	ingestor := Ingestor{
		Store: st, StagingDir: staging, MinFreeBytes: 10,
		Space: func(string) (StorageSpace, error) {
			spaceChecks++
			if spaceChecks == 1 {
				return StorageSpace{FreeBytes: 100, TotalBytes: 100}, nil
			}
			return StorageSpace{FreeBytes: 9, TotalBytes: 100}, nil
		},
		Reader: fakeReader{result: ReadResult{MediaType: "dvd", Titles: []Title{
			{ID: "1", Name: "Feature", Kind: "movie", SizeBytes: 22, StagedFile: "feature.mkv"},
		}}},
	}
	_, err = ingestor.Ingest(context.Background(), Drive{ID: "fake"}, "batch", nil)
	if !errors.Is(err, ErrInsufficientStagingSpace) {
		t.Fatalf("Ingest error = %v, want insufficient staging space", err)
	}
	jobs, err := st.ListDiscJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("jobs after low-space abort = %+v", jobs)
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("partial staging entries = %v", entries)
	}
}
