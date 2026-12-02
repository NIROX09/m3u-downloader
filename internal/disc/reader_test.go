package disc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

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

type fakeSelectedReader struct {
	fakeReader
}

func (r fakeSelectedReader) ReadSelected(
	ctx context.Context,
	drive Drive,
	outputDir string,
	progress ProgressFunc,
	titleIDs []string,
) (ReadResult, error) {
	selected := make(map[string]bool, len(titleIDs))
	for _, id := range titleIDs {
		selected[id] = true
	}
	result := r.result
	result.Titles = make([]Title, 0, len(titleIDs))
	for _, title := range r.result.Titles {
		if selected[title.ID] {
			result.Titles = append(result.Titles, title)
		}
	}
	return (fakeReader{result: result, readErr: r.readErr}).Read(
		ctx, drive, outputDir, progress)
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
			MediaType: "dvd", VolumeName: "Test/ Disc",
			Titles: []Title{
				{ID: "1", Name: "Feature", Kind: "movie", SizeBytes: 22, StagedFile: "feature.mkv"},
				{ID: "2", Name: "Extras", Kind: "extra", SizeBytes: 22, StagedFile: "extras/behind-scenes.mkv"},
			},
		}},
	}
	progressCalled := false
	ids, err := ingestor.Ingest(context.Background(), Drive{ID: "fake", VolumeName: "Fallback"}, "batch",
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
	if jobs[0].ManifestPath == "" || jobs[0].ManifestPath != jobs[1].ManifestPath {
		t.Fatalf("manifest paths = %q, %q", jobs[0].ManifestPath, jobs[1].ManifestPath)
	}
	manifest, err := ReadDiscManifest(jobs[0].ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.DiscKey != jobs[0].DiscKey || manifest.VolumeName != "Test/ Disc" ||
		len(manifest.Metadata.Titles) != 2 || len(manifest.Files) != 2 {
		t.Fatalf("disc manifest metadata = %+v", manifest)
	}
	for _, job := range jobs {
		if !strings.HasPrefix(filepath.Base(job.SourcePath), "Test Disc_") {
			t.Errorf("staged file %q does not start with the disc name", job.SourcePath)
		}
		info, err := os.Stat(job.SourcePath)
		if err != nil || info.Size() == 0 {
			t.Fatalf("staged source %q: info=%v err=%v", job.SourcePath, info, err)
		}
		var found bool
		for _, file := range manifest.Files {
			if file.CurrentLocation == job.SourcePath {
				found = true
				if file.TransferStatus != "staged" || file.StagedFilename != filepath.Base(job.SourcePath) {
					t.Errorf("manifest file = %+v", file)
				}
			}
			if err := UpdateDiscManifestMappings(jobs[0].ManifestPath, []DiscManifestMappingUpdate{{
				CurrentLocation: manifest.Files[1].CurrentLocation,
				Mapping:         manifest.Files[1].Mapping,
			}}); err != nil {
				t.Fatal(err)
			}
			manifest, err = ReadDiscManifest(jobs[0].ManifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if manifest.Files[1].TransferStatus != "staged" {
				t.Fatalf("mapping a staged file marked it as %q", manifest.Files[1].TransferStatus)
			}
		}
		if !found {
			t.Errorf("staged file %q is missing from the disc manifest", job.SourcePath)
		}
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "Test Disc-staged-") {
		t.Fatalf("staging entries = %v, want a published folder starting with the disc name", entries)
	}
}

type fakeIdentifier struct {
	results map[string]Identification
	err     error
}

func (i fakeIdentifier) Identify(context.Context, Drive, ReadResult) (map[string]Identification, error) {
	return i.results, i.err
}

func TestIngestPersistsVerifiedIdentification(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ingestor := Ingestor{
		Store: st, StagingDir: filepath.Join(t.TempDir(), "Discs"),
		Identifier: fakeIdentifier{results: map[string]Identification{
			"episode.mkv": {
				ItemType: "episode", SeriesTitle: "Example Show",
				SeasonNumber: 2, EpisodeNumber: 4, Confidence: "high",
				Methods: []string{"TheDiscDB"},
			},
		}},
		Reader: fakeReader{result: ReadResult{
			MediaType: "dvd",
			Titles: []Title{{
				ID: "1", Name: "Episode", Kind: "unknown",
				SizeBytes: 22, DurationSec: 2400, StagedFile: "episode.mkv",
			}},
		}},
	}
	if _, err := ingestor.Ingest(context.Background(), Drive{ID: "fake"}, "batch", nil); err != nil {
		t.Fatal(err)
	}
	jobs, err := st.ListDiscJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].RecognitionJSON == "" {
		t.Fatalf("stored recognition = %+v", jobs)
	}
	var recognition Identification
	if err := json.Unmarshal([]byte(jobs[0].RecognitionJSON), &recognition); err != nil {
		t.Fatal(err)
	}
	if recognition.Confidence != "high" || recognition.EpisodeNumber != 4 ||
		recognition.SeriesTitle != "Example Show" {
		t.Fatalf("stored identification = %+v", recognition)
	}
}

func TestIngestSelectedPreservesRecognitionAndMapsHighConfidenceTitles(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	moviesDir := filepath.Join(t.TempDir(), "Movies")
	identifications := map[string]Identification{
		"title_t00.mkv": {
			ItemType: "movie", Title: "Top Gun: Maverick",
			DiscSourceFilename: "00001.mpls", Year: 2022, Confidence: "high",
		},
		"title_t01.mkv": {
			ItemType: "extra", Title: "Breaking New Ground - Filming Top Gun: Maverick",
			DiscSourceFilename: "00636.m2ts", Year: 2022,
			SeriesTitle: "Top Gun: Maverick", ExtraScope: "movie",
			ExtraCategory: "behindthescenes", Confidence: "high",
		},
	}
	recognitionJSON, err := json.Marshal(identifications)
	if err != nil {
		t.Fatal(err)
	}
	reader := fakeSelectedReader{fakeReader: fakeReader{result: ReadResult{
		MediaType: "bluray", VolumeName: "Top Gun: Maverick",
		Titles: []Title{
			{ID: "0", Name: "Feature", Kind: "unknown", DurationSec: 7814, SizeBytes: 22, StagedFile: "title_t00.mkv"},
			{ID: "1", Name: "Extra", Kind: "unknown", DurationSec: 476, SizeBytes: 22, StagedFile: "title_t01.mkv"},
		},
	}}}
	ingestor := Ingestor{
		Reader: reader, Identifier: fakeIdentifier{err: errors.New("post-read lookup unavailable")},
		Store: st, StagingDir: filepath.Join(t.TempDir(), "Discs"), MoviesDir: moviesDir,
		MinFreeBytes: 1,
		Space: func(string) (StorageSpace, error) {
			return StorageSpace{FreeBytes: 100, TotalBytes: 100}, nil
		},
	}
	if _, err := ingestor.IngestSelectedWithRecognition(
		ctx, Drive{ID: "E:", VolumeName: "Top Gun: Maverick"}, "quick",
		[]string{"0", "1"}, string(recognitionJSON), nil,
	); err != nil {
		t.Fatal(err)
	}

	jobs, err := st.ListDiscJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 {
		t.Fatalf("staged jobs=%+v", jobs)
	}
	wantMoviePath := filepath.Join(
		moviesDir, "Top Gun Maverick (2022)", "Top Gun Maverick (2022).mkv",
	)
	wantExtraPath := filepath.Join(
		moviesDir, "Top Gun Maverick (2022)",
		"Breaking New Ground - Filming Top Gun Maverick-behindthescenes.mkv",
	)
	if jobs[0].ItemType != "movie" || jobs[0].DestPath != wantMoviePath ||
		jobs[0].Title != "Top Gun: Maverick" {
		t.Errorf("movie job mapping=%+v, want destination %q", jobs[0], wantMoviePath)
	}
	if jobs[1].ItemType != "extra" || jobs[1].ExtraScope != "movie" ||
		jobs[1].ExtraCategory != "behindthescenes" || jobs[1].DestPath != wantExtraPath {
		t.Errorf("extra job mapping=%+v, want destination %q", jobs[1], wantExtraPath)
	}
	var extraRecognition Identification
	if err := json.Unmarshal([]byte(jobs[1].RecognitionJSON), &extraRecognition); err != nil {
		t.Fatal(err)
	}
	if extraRecognition.Confidence != "high" ||
		extraRecognition.DiscSourceFilename != "00636.m2ts" {
		t.Fatalf("cached extra recognition was lost: %+v", extraRecognition)
	}

	manifest, err := ReadDiscManifest(jobs[0].ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range manifest.Files {
		switch file.TitleID {
		case "0":
			if file.DiscSourceFilename != "00001.mpls" ||
				file.Mapping.DestPath != wantMoviePath || file.TransferStatus != "staged" {
				t.Errorf("main movie manifest entry=%+v", file)
			}
		case "1":
			if file.DiscSourceFilename != "00636.m2ts" ||
				file.Mapping.ExtraCategory != "behindthescenes" ||
				file.Mapping.DestPath != wantExtraPath || file.TransferStatus != "staged" {
				t.Errorf("extra manifest entry=%+v", file)
			}
		}
	}
}

func TestRecognitionJSONForFileMatchesDiscPrefixedTitle(t *testing.T) {
	identification := Identification{
		ItemType: "movie", Title: "Top Gun: Maverick", Confidence: "high",
	}
	data, err := recognitionJSONForFile(
		filepath.Join("Top Gun Maverick-staged", "Top Gun Maverick_title_t00.mkv"),
		map[string]Identification{"title_t00.mkv": identification}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	var got Identification
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatal(err)
	}
	if got.Confidence != "high" || got.Title != identification.Title {
		t.Fatalf("recognition for prefixed staged title = %+v", got)
	}
}

func TestRecognitionJSONForFileRejectsAmbiguousPrefixedTitle(t *testing.T) {
	data, err := recognitionJSONForFile(
		"Disc_disc_title_t00.mkv",
		map[string]Identification{
			"title_t00.mkv":      {ItemType: "movie", Title: "First", Confidence: "high"},
			"disc_title_t00.mkv": {ItemType: "movie", Title: "Second", Confidence: "high"},
		}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	var got Identification
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatal(err)
	}
	if got.Confidence != "low" {
		t.Fatalf("ambiguous title recognition = %+v, want low confidence", got)
	}
}

func TestReidentifyStagedDiscPersistsRecommendationWithoutChangingMapping(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	source := filepath.Join(t.TempDir(), "episode.mkv")
	if err := os.WriteFile(source, []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "E:1234:TEST_DISC", MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", SourcePath: source, TotalBytes: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	ingestor := Ingestor{
		Store: st,
		Reader: fakeReader{result: ReadResult{
			MediaType: "dvd",
			Titles: []Title{{
				StagedFile: "episode.mkv", DurationSec: 2400,
			}},
		}},
		Identifier: fakeIdentifier{results: map[string]Identification{
			"episode.mkv": {
				ItemType: "episode", SeriesTitle: "Example Show",
				SeasonNumber: 2, EpisodeNumber: 4, Confidence: "high",
			},
		}},
	}
	if err := ingestor.ReidentifyStagedDisc(ctx, Drive{
		ID: "E:", MediaID: "E:1234:TEST_DISC", VolumeName: "TEST_DISC",
	}); err != nil {
		t.Fatal(err)
	}
	job, err := st.GetDiscJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var recommendation Identification
	if err := json.Unmarshal([]byte(job.RecognitionJSON), &recommendation); err != nil {
		t.Fatal(err)
	}
	if recommendation.Confidence != "high" || recommendation.EpisodeNumber != 4 ||
		job.ItemType != "unknown" {
		t.Fatalf("reidentified job = %+v, recommendation = %+v", job, recommendation)
	}
}

func TestReidentifyStagedDiscRefreshesOlderLookupVersion(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	source := filepath.Join(t.TempDir(), "episode.mkv")
	if err := os.WriteFile(source, []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "E:1234:TEST_DISC", MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", SourcePath: source, TotalBytes: 6,
	})
	if err != nil {
		t.Fatal(err)
	}
	oldRecognition := `{"confidence":"low","lookup_version":1}`
	if err := st.UpdateDiscJobRecognition(ctx, id, oldRecognition); err != nil {
		t.Fatal(err)
	}
	ingestor := Ingestor{
		Store: st,
		Reader: fakeReader{result: ReadResult{
			MediaType: "dvd",
			Titles: []Title{{
				StagedFile: "episode.mkv", DurationSec: 2400,
			}},
		}},
		Identifier: fakeIdentifier{results: map[string]Identification{
			"episode.mkv": {
				ItemType: "episode", SeriesTitle: "Example Show",
				SeasonNumber: 2, EpisodeNumber: 4, Confidence: "high",
				LookupVersion: theDiscDBLookupVersion,
			},
		}},
	}
	if err := ingestor.ReidentifyStagedDisc(ctx, Drive{
		ID: "E:", MediaID: "E:1234:TEST_DISC", VolumeName: "TEST_DISC",
	}); err != nil {
		t.Fatal(err)
	}
	job, err := st.GetDiscJob(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var recommendation Identification
	if err := json.Unmarshal([]byte(job.RecognitionJSON), &recommendation); err != nil {
		t.Fatal(err)
	}
	if recommendation.LookupVersion != theDiscDBLookupVersion ||
		recommendation.Confidence != "high" || recommendation.EpisodeNumber != 4 {
		t.Fatalf("refreshed recognition = %+v", recommendation)
	}
}

func TestReidentifyStagedDiscAgainstInsertedMedia(t *testing.T) {
	if os.Getenv("PMM_DISC_REIDENTIFY_TEST") != "1" {
		t.Skip("set PMM_DISC_REIDENTIFY_TEST=1 to identify the inserted disc against staged jobs")
	}
	if runtime.GOOS != "windows" {
		t.Skip("inserted-disc identification requires Windows")
	}
	executable := os.Getenv("MAKEMKV_TEST_EXECUTABLE")
	driveID := os.Getenv("MAKEMKV_TEST_DRIVE")
	databasePath := os.Getenv("PMM_DISC_TEST_DATABASE")
	discKey := os.Getenv("PMM_DISC_TEST_KEY")
	if executable == "" || driveID == "" || databasePath == "" || discKey == "" {
		t.Fatal("MakeMKV executable, drive, database path, and disc key are required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	st, err := store.Open(databasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reader := &MakeMKVReader{
		Executable: executable, Drive: driveID, Timeout: 2 * time.Minute,
	}
	drives, err := reader.ListDrives(ctx)
	if err != nil {
		t.Fatal(err)
	}
	drive := findDrive(drives, driveID)
	if drive == nil || !drive.MediaPresent || drive.MediaID != discKey {
		t.Fatalf("inserted drive does not match staged disc key %q: %+v", discKey, drive)
	}
	ingestor := Ingestor{
		Reader: reader,
		Identifier: tracedDiscIdentifier{
			t: t,
			identifier: &TheDiscDBIdentifier{
				Client: &http.Client{Transport: discTestHTTPTrace{
					t: t, next: http.DefaultTransport, discTitle: drive.VolumeName,
				}},
			},
		},
		Store: st,
	}
	if err := ingestor.ReidentifyStagedDisc(ctx, *drive); err != nil {
		t.Fatal(err)
	}
	jobs, err := st.ListDiscJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	refreshed := 0
	identified := 0
	for _, job := range jobs {
		if job.DiscKey != discKey || job.RecognitionJSON == "" {
			continue
		}
		var recognition Identification
		if err := json.Unmarshal([]byte(job.RecognitionJSON), &recognition); err != nil {
			t.Fatalf("decode refreshed recognition for %s: %v", filepath.Base(job.SourcePath), err)
		}
		if recognition.LookupVersion != theDiscDBLookupVersion {
			t.Errorf("recognition for %s has lookup version %d, want %d",
				filepath.Base(job.SourcePath), recognition.LookupVersion, theDiscDBLookupVersion)
			continue
		}
		refreshed++
		if recognition.Confidence == "high" {
			identified++
			t.Logf("%s -> %s (%s)", filepath.Base(job.SourcePath), recognition.Title, recognition.ItemType)
		}
	}
	if refreshed == 0 {
		t.Fatal("no staged jobs received current-version recognition metadata")
	}
	if identified == 0 {
		result, err := reader.Inspect(ctx, *drive)
		if err != nil {
			t.Fatalf("inspect inserted disc for diagnostics: %v", err)
		}
		_, err = ingestor.Identifier.Identify(ctx, *drive, result)
		if err != nil {
			t.Logf("direct diagnostic identification failed: %v", err)
		}
		t.Fatal("TheDiscDB did not produce any high-confidence matches for the inserted disc")
	}
	t.Logf("refreshed %d staged files; high-confidence matches=%d", refreshed, identified)
}

type tracedDiscIdentifier struct {
	t          *testing.T
	identifier Identifier
}

func (i tracedDiscIdentifier) Identify(
	ctx context.Context,
	drive Drive,
	result ReadResult,
) (map[string]Identification, error) {
	i.t.Logf("disc metadata: drive=%q volume=%q type=%s titles=%d",
		drive.ID, result.VolumeName, result.MediaType, len(result.Titles))
	for _, title := range result.Titles {
		i.t.Logf("MakeMKV title: id=%q name=%q runtime=%ds",
			title.ID, title.Name, title.DurationSec)
	}
	root := strings.TrimRight(drive.ID, `\/`) + string(os.PathSeparator)
	playlists, err := readBluRayPlaylists(filepath.Join(root, "BDMV", "PLAYLIST"))
	if err != nil {
		i.t.Logf("read local playlist diagnostics: %v", err)
	} else {
		for _, playlist := range playlists {
			if playlist.Duration >= 3600 {
				segmentPreview := playlist.Segments
				if len(segmentPreview) > 4 {
					segmentPreview = segmentPreview[:4]
				}
				i.t.Logf("local playlist: file=%s segments=%d first=%v runtime=%.0fs",
					playlist.File, len(playlist.Segments), segmentPreview, playlist.Duration)
			}
		}
	}
	matches, err := i.identifier.Identify(ctx, drive, result)
	if err != nil {
		i.t.Logf("TheDiscDB identification error: %v", err)
		return matches, err
	}
	for filename, match := range matches {
		i.t.Logf("identified %s as %+v", filename, match)
	}
	return matches, nil
}

type discTestHTTPTrace struct {
	t         *testing.T
	next      http.RoundTripper
	discTitle string
}

func (trace discTestHTTPTrace) RoundTrip(request *http.Request) (*http.Response, error) {
	requestBody, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, err
	}
	request.Body = io.NopCloser(strings.NewReader(string(requestBody)))
	response, err := trace.next.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxDiscDBResponseBytes+1))
	if err != nil {
		response.Body.Close()
		return nil, err
	}
	response.Body.Close()
	response.Body = io.NopCloser(strings.NewReader(string(responseBody)))

	var requestData struct {
		Variables map[string]string `json:"variables"`
	}
	if err := json.Unmarshal(requestBody, &requestData); err == nil {
		trace.t.Logf("TheDiscDB query variables: %v (HTTP %d)",
			requestData.Variables, response.StatusCode)
	}
	var decoded discDBGraphQLResponse
	if err := json.Unmarshal(responseBody, &decoded); err == nil {
		for _, media := range decoded.Data.MediaItems.Nodes {
			if !discTitlesMatch(trace.discTitle, media.Title) {
				continue
			}
			for _, release := range media.Releases {
				for _, disc := range release.Discs {
					trace.t.Logf("TheDiscDB candidate: %q (%d), %s, %d playlist titles",
						media.Title, media.Year, disc.Format, len(disc.Titles))
					for _, title := range disc.Titles {
						normalized, err := normalizeDiscDBTitle(title)
						if err == nil && normalized.Duration >= 3600 {
							trace.t.Logf("TheDiscDB feature: source=%q segments=%q runtime=%.0fs item=%q type=%q season=%s episode=%s",
								title.SourceFile, title.SegmentMap, normalized.Duration,
								title.Item.Title, title.Item.Kind, title.Item.Season, title.Item.Episode)
						}
					}
				}
			}
		}
		for _, apiError := range decoded.Errors {
			trace.t.Logf("TheDiscDB GraphQL error: %s", apiError.Message)
		}
	}
	return response, nil
}

func TestIngestKeepsStagedMediaWhenIdentificationIsUnavailable(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ingestor := Ingestor{
		Store: st, StagingDir: filepath.Join(t.TempDir(), "Discs"),
		Identifier: fakeIdentifier{err: errors.New("TheDiscDB unavailable")},
		Reader: fakeReader{result: ReadResult{
			MediaType: "dvd",
			Titles: []Title{{
				ID: "1", Name: "Episode", Kind: "unknown",
				SizeBytes: 22, DurationSec: 2400, StagedFile: "episode.mkv",
			}},
		}},
	}
	if _, err := ingestor.Ingest(context.Background(), Drive{ID: "fake"}, "batch", nil); err != nil {
		t.Fatalf("identification failure aborted staging: %v", err)
	}
	jobs, err := st.ListDiscJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("staged jobs = %+v", jobs)
	}
	var recognition Identification
	if err := json.Unmarshal([]byte(jobs[0].RecognitionJSON), &recognition); err != nil {
		t.Fatal(err)
	}
	if recognition.Confidence != "low" || len(recognition.Warnings) != 1 ||
		recognition.Warnings[0] != "Automatic lookup failed: TheDiscDB unavailable" {
		t.Fatalf("identification warning = %+v", recognition)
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
