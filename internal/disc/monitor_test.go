package disc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/store"
)

type automaticTestReader struct {
	drive Drive
}

func (r automaticTestReader) ListDrives(context.Context) ([]Drive, error) {
	return []Drive{r.drive}, nil
}

func (r automaticTestReader) Inspect(context.Context, Drive) (ReadResult, error) {
	return ReadResult{MediaType: "dvd", Titles: []Title{
		{ID: "1", Name: "Feature", Kind: "unknown", SizeBytes: 16, StagedFile: "feature.mkv"},
	}}, nil
}

func (r automaticTestReader) Read(
	_ context.Context,
	_ Drive,
	outputDir string,
	_ ProgressFunc,
) (ReadResult, error) {
	if err := os.WriteFile(filepath.Join(outputDir, "feature.mkv"), []byte("synthetic disc"), 0o600); err != nil {
		return ReadResult{}, err
	}
	return ReadResult{MediaType: "dvd", Titles: []Title{
		{ID: "1", Name: "Feature", Kind: "unknown", SizeBytes: 16, StagedFile: "feature.mkv"},
	}}, nil
}

type automaticSelectiveTestReader struct {
	drive        Drive
	selectedRead [][]string
}

func (r *automaticSelectiveTestReader) ListDrives(context.Context) ([]Drive, error) {
	return []Drive{r.drive}, nil
}

func (r *automaticSelectiveTestReader) Inspect(context.Context, Drive) (ReadResult, error) {
	return ReadResult{MediaType: "dvd", VolumeName: "TEST_DISC", Titles: []Title{
		{ID: "1", Name: "Feature", Kind: "unknown", SizeBytes: 16, StagedFile: "feature.mkv"},
		{ID: "2", Name: "Extra", Kind: "unknown", SizeBytes: 16, StagedFile: "extra.mkv"},
	}}, nil
}

func (r *automaticSelectiveTestReader) Read(context.Context, Drive, string, ProgressFunc) (ReadResult, error) {
	return ReadResult{}, errors.New("full read should not be called in selective mode")
}

func (r *automaticSelectiveTestReader) ReadSelected(
	_ context.Context,
	_ Drive,
	outputDir string,
	_ ProgressFunc,
	titleIDs []string,
) (ReadResult, error) {
	r.selectedRead = append(r.selectedRead, append([]string(nil), titleIDs...))
	var titles []Title
	all := map[string]Title{
		"1": {ID: "1", Name: "Feature", Kind: "unknown", SizeBytes: 16, StagedFile: "feature.mkv"},
		"2": {ID: "2", Name: "Extra", Kind: "unknown", SizeBytes: 16, StagedFile: "extra.mkv"},
	}
	for _, id := range titleIDs {
		title, ok := all[id]
		if !ok {
			return ReadResult{}, errors.New("unknown title")
		}
		if err := os.WriteFile(filepath.Join(outputDir, title.StagedFile), []byte("synthetic title"), 0o600); err != nil {
			return ReadResult{}, err
		}
		titles = append(titles, title)
	}
	return ReadResult{MediaType: "dvd", VolumeName: "TEST_DISC", Titles: titles}, nil
}

func TestAutomaticReaderStagesDetectedDiscOnlyOnce(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	drive := Drive{ID: "E:", MediaPresent: true, VolumeName: "TEST_DISC", MediaID: "E:1234:TEST_DISC"}
	reader := automaticTestReader{drive: drive}
	ingestor := &Ingestor{
		Reader: reader, Store: st, StagingDir: filepath.Join(t.TempDir(), "discs"),
		MinFreeBytes: 1,
		Space: func(string) (StorageSpace, error) {
			return StorageSpace{FreeBytes: 100, TotalBytes: 100}, nil
		},
	}
	automatic := &AutomaticReader{Reader: reader, Ingestor: ingestor, Drive: "E:"}
	retryAfter := make(map[string]time.Time)

	if err := automatic.scan(ctx, retryAfter); err != nil {
		t.Fatal(err)
	}
	if err := automatic.scan(ctx, retryAfter); err != nil {
		t.Fatal(err)
	}
	jobs, err := st.ListDiscJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].DiscKey != drive.MediaID {
		t.Fatalf("jobs after repeated media detection = %+v", jobs)
	}
}

func TestAutomaticReaderManuallyRereadsPreviouslyStagedDisc(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	drive := Drive{ID: "E:", MediaPresent: true, VolumeName: "TEST_DISC", MediaID: "E:1234:TEST_DISC"}
	reader := automaticTestReader{drive: drive}
	ingestor := &Ingestor{
		Reader: reader, Store: st, StagingDir: filepath.Join(t.TempDir(), "discs"),
		MinFreeBytes: 1,
		Space: func(string) (StorageSpace, error) {
			return StorageSpace{FreeBytes: 100, TotalBytes: 100}, nil
		},
	}
	automatic := &AutomaticReader{Reader: reader, Ingestor: ingestor, Drive: "E:"}
	retryAfter := make(map[string]time.Time)
	if err := automatic.scan(ctx, retryAfter); err != nil {
		t.Fatal(err)
	}
	firstJobs, err := st.ListDiscJobs(ctx)
	if err != nil || len(firstJobs) != 1 {
		t.Fatalf("initial jobs=%+v err=%v", firstJobs, err)
	}

	requestID, err := st.QueueDiscReread(ctx, "E:", drive.MediaID, drive.VolumeName)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDiscReadingPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := automatic.scan(ctx, retryAfter); err != nil {
		t.Fatal(err)
	}
	jobs, err := st.ListDiscJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].DiscKey == jobs[1].DiscKey {
		t.Fatalf("reread jobs=%+v; expected a separate second run", jobs)
	}
	for _, job := range jobs {
		if job.Mode != "batch" {
			t.Errorf("reread job mode=%q, want configured batch mode", job.Mode)
		}
	}
	readJobs, err := st.ListDiscReadJobs(ctx)
	if err != nil || len(readJobs) != 2 {
		t.Fatalf("disc read jobs=%+v err=%v", readJobs, err)
	}
	for _, readJob := range readJobs {
		if readJob.Status != "staged" {
			t.Errorf("read job status=%q, want staged", readJob.Status)
		}
	}
	if active, err := st.HasActiveDiscReread(ctx, "E:"); err != nil || active {
		t.Fatalf("reread request active=%t err=%v", active, err)
	}
	if requestID <= 0 {
		t.Fatalf("invalid reread request id %d", requestID)
	}
}

func TestManualDiscRereadHonorsSelectiveMode(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetDiscMode(ctx, "selective"); err != nil {
		t.Fatal(err)
	}
	drive := Drive{ID: "E:", MediaPresent: true, VolumeName: "TEST_DISC", MediaID: "E:1234:TEST_DISC"}
	if started, err := st.BeginDiscRead(ctx, drive.MediaID, drive.ID, drive.VolumeName); err != nil || !started {
		t.Fatalf("seed read started=%t err=%v", started, err)
	}
	if err := st.CompleteDiscRead(ctx, drive.MediaID, "dvd"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: drive.MediaID, MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", SourcePath: filepath.Join(t.TempDir(), "existing.mkv"),
	}); err != nil {
		t.Fatal(err)
	}
	requestID, err := st.QueueDiscReread(ctx, "E:", drive.MediaID, drive.VolumeName)
	if err != nil {
		t.Fatal(err)
	}

	reader := &automaticSelectiveTestReader{drive: drive}
	ingestor := &Ingestor{
		Reader: reader, Store: st, StagingDir: filepath.Join(t.TempDir(), "discs"),
		MinFreeBytes: 1,
		Space: func(string) (StorageSpace, error) {
			return StorageSpace{FreeBytes: 100, TotalBytes: 100}, nil
		},
		Identifier: fakeIdentifier{results: map[string]Identification{
			"feature.mkv": {
				ItemType: "episode", SeriesTitle: "Example", SeasonNumber: 1, EpisodeNumber: 2,
			},
		}},
	}
	automatic := &AutomaticReader{Reader: reader, Ingestor: ingestor, Drive: "E:"}
	if err := automatic.scan(ctx, make(map[string]time.Time)); err != nil {
		t.Fatal(err)
	}
	jobs, err := st.ListDiscJobs(ctx)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("disc jobs after metadata-only reread=%+v err=%v", jobs, err)
	}
	previews, err := st.ListDiscTitlePreviews(ctx)
	if err != nil || len(previews) != 1 {
		t.Fatalf("title previews=%+v err=%v", previews, err)
	}
	if !previews[0].MetadataOnly || previews[0].RecognitionJSON == "" {
		t.Fatalf("metadata preview=%+v", previews[0])
	}
	if err := st.SelectDiscTitles(ctx, previews[0].DiscKey, []string{"1"}); err != nil {
		t.Fatalf("select titles from metadata preview: %v", err)
	}
	if err := automatic.scan(ctx, make(map[string]time.Time)); err != nil {
		t.Fatal(err)
	}
	jobs, err = st.ListDiscJobs(ctx)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("disc jobs after selected metadata reread=%+v err=%v", jobs, err)
	}
	if len(reader.selectedRead) != 1 || len(reader.selectedRead[0]) != 1 || reader.selectedRead[0][0] != "1" {
		t.Fatalf("selected manual MakeMKV title calls = %+v", reader.selectedRead)
	}
	if active, err := st.HasActiveDiscReread(ctx, "E:"); err != nil || active {
		t.Fatalf("reread request active=%t err=%v", active, err)
	}
	var requestStatus string
	if err := st.DB().QueryRowContext(ctx,
		`SELECT status FROM disc_reread_requests WHERE id=?`, requestID).Scan(&requestStatus); err != nil {
		t.Fatal(err)
	}
	if requestStatus != "completed" {
		t.Fatalf("reread request status=%q, want completed", requestStatus)
	}
	readJobs, err := st.ListDiscReadJobs(ctx)
	if err != nil || len(readJobs) != 2 {
		t.Fatalf("read jobs after metadata-only reread=%+v err=%v", readJobs, err)
	}
}

func TestDiscMetadataRereadDoesNotStageTitleFiles(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetDiscMode(ctx, "quick"); err != nil {
		t.Fatal(err)
	}
	drive := Drive{ID: "E:", MediaPresent: true, VolumeName: "TEST_DISC", MediaID: "E:1234:TEST_DISC"}
	if _, err := st.QueueDiscMetadataReread(ctx, "E:", drive.MediaID, drive.VolumeName); err != nil {
		t.Fatal(err)
	}
	reader := &automaticSelectiveTestReader{drive: drive}
	ingestor := &Ingestor{
		Reader: reader, Store: st, StagingDir: filepath.Join(t.TempDir(), "discs"),
		MinFreeBytes: 1,
		Space: func(string) (StorageSpace, error) {
			return StorageSpace{FreeBytes: 100, TotalBytes: 100}, nil
		},
	}
	automatic := &AutomaticReader{Reader: reader, Ingestor: ingestor, Drive: "E:"}
	if err := automatic.scan(ctx, make(map[string]time.Time)); err != nil {
		t.Fatal(err)
	}
	jobs, err := st.ListDiscJobs(ctx)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("disc jobs after metadata reread=%+v err=%v", jobs, err)
	}
	previews, err := st.ListDiscTitlePreviews(ctx)
	if err != nil || len(previews) != 1 || !previews[0].MetadataOnly {
		t.Fatalf("metadata previews=%+v err=%v", previews, err)
	}
	if err := st.SelectDiscTitles(ctx, previews[0].DiscKey, []string{"2"}); err != nil {
		t.Fatalf("select from metadata-only preview: %v", err)
	}
	if err := automatic.scan(ctx, make(map[string]time.Time)); err != nil {
		t.Fatal(err)
	}
	jobs, err = st.ListDiscJobs(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Title != "Extra" {
		t.Fatalf("jobs after selected metadata read=%+v err=%v", jobs, err)
	}
	if len(reader.selectedRead) != 1 || len(reader.selectedRead[0]) != 1 || reader.selectedRead[0][0] != "2" {
		t.Fatalf("selected title calls after metadata read = %+v", reader.selectedRead)
	}
}

func TestAutomaticReaderSelectiveModeWaitsForTitleSelection(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetDiscMode(ctx, "selective"); err != nil {
		t.Fatal(err)
	}

	drive := Drive{ID: "E:", MediaPresent: true, VolumeName: "TEST_DISC", MediaID: "E:1234:TEST_DISC"}
	reader := &automaticSelectiveTestReader{drive: drive}
	ingestor := &Ingestor{
		Reader: reader, Store: st, StagingDir: filepath.Join(t.TempDir(), "discs"),
		MinFreeBytes: 1,
		Space: func(string) (StorageSpace, error) {
			return StorageSpace{FreeBytes: 100, TotalBytes: 100}, nil
		},
		Identifier: fakeIdentifier{results: map[string]Identification{
			"feature.mkv": {ItemType: "movie", Title: "Example Feature", Year: 2024},
		}},
	}
	automatic := &AutomaticReader{Reader: reader, Ingestor: ingestor, Drive: "E:"}
	retryAfter := make(map[string]time.Time)
	if err := automatic.scan(ctx, retryAfter); err != nil {
		t.Fatal(err)
	}
	previews, err := st.ListDiscTitlePreviews(ctx)
	if err != nil || len(previews) != 1 || previews[0].Status != "awaiting_selection" {
		t.Fatalf("title preview after inspection = %+v, error = %v", previews, err)
	}
	if !strings.Contains(previews[0].RecognitionJSON, "Example Feature") {
		t.Fatalf("title preview recognition = %s", previews[0].RecognitionJSON)
	}
	jobs, err := st.ListDiscJobs(ctx)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("jobs before selection = %+v, error = %v", jobs, err)
	}
	if err := st.SelectDiscTitles(ctx, drive.MediaID, []string{"1"}); err != nil {
		t.Fatal(err)
	}
	if err := automatic.scan(ctx, retryAfter); err != nil {
		t.Fatal(err)
	}
	jobs, err = st.ListDiscJobs(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Mode != "quick" || jobs[0].Title != "Feature" {
		t.Fatalf("selected staged jobs = %+v, error = %v", jobs, err)
	}
	if len(reader.selectedRead) != 1 || len(reader.selectedRead[0]) != 1 || reader.selectedRead[0][0] != "1" {
		t.Fatalf("MakeMKV selected-title calls = %+v", reader.selectedRead)
	}
	previews, err = st.ListDiscTitlePreviews(ctx)
	if err != nil || len(previews) != 0 {
		t.Fatalf("previews after staging = %+v, error = %v", previews, err)
	}
}

func TestAutomaticReaderPauseDefersDiscInspection(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetDiscReadingPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	drive := Drive{ID: "E:", MediaPresent: true, VolumeName: "TEST_DISC", MediaID: "E:1234:TEST_DISC"}
	reader := &automaticSelectiveTestReader{drive: drive}
	automatic := &AutomaticReader{
		Reader: reader,
		Ingestor: &Ingestor{
			Reader: reader, Store: st, StagingDir: filepath.Join(t.TempDir(), "discs"),
			MinFreeBytes: 1,
		},
		Drive: "E:",
	}
	if err := automatic.scan(ctx, make(map[string]time.Time)); err != nil {
		t.Fatal(err)
	}
	previews, err := st.ListDiscTitlePreviews(ctx)
	if err != nil || len(previews) != 0 {
		t.Fatalf("previews during pause = %+v, error = %v", previews, err)
	}
	readJobs, err := st.ListDiscReadJobs(ctx)
	if err != nil || len(readJobs) != 0 {
		t.Fatalf("read jobs during pause = %+v, error = %v", readJobs, err)
	}
}
