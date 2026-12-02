package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/Thiritin/m3u-downloader/internal/catalog"
	"github.com/Thiritin/m3u-downloader/internal/disc"
	"github.com/Thiritin/m3u-downloader/internal/plex"
	"github.com/Thiritin/m3u-downloader/internal/store"
)

func TestDiscGroupMappingHTTP(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	moviesDir := filepath.Join(t.TempDir(), "Movies")
	seriesDir := filepath.Join(t.TempDir(), "Series")
	handler, err := New(st, nil, catalog.EnqueueConfig{
		MoviesDir: moviesDir,
		SeriesDir: seriesDir,
	}).Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}

	episodeNames := []string{"episode10.mkv", "episode02.mkv", "episode03.mkv"}
	episodeIDs := make(map[int64]bool)
	for _, name := range episodeNames {
		id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
			DiscKey: "series-disc", MediaType: "bluray", Mode: "batch",
			ItemType: "unknown", Title: name, SourcePath: filepath.Join("stage", name),
		})
		if err != nil {
			t.Fatal(err)
		}
		episodeIDs[id] = true
	}
	seriesBody, err := json.Marshal(map[string]any{
		"disc_key": "series-disc", "item_type": "episode",
		"series_title": "Test Series", "season_number": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	seriesRequest := httptest.NewRequest(http.MethodPatch, "/api/discs/mapping", bytes.NewReader(seriesBody))
	seriesResponse := httptest.NewRecorder()
	handler.ServeHTTP(seriesResponse, seriesRequest)
	if seriesResponse.Code != http.StatusOK {
		t.Fatalf("series mapping status = %d: %s", seriesResponse.Code, seriesResponse.Body.String())
	}

	movieNames := []string{"title_t00.mkv", "title_t01.mkv", "title_t02.mkv"}
	movieIDs := make([]int64, 0, len(movieNames))
	for _, name := range movieNames {
		recognitionJSON := ""
		switch name {
		case movieNames[0]:
			recognitionJSON = `{"confidence":"high","item_type":"movie","title":"Test Movie","year":2024}`
		case movieNames[1]:
			recognitionJSON = `{"confidence":"high","item_type":"extra","title":"DiscDB Making Of","extra_scope":"movie","extra_category":"behindthescenes"}`
		case movieNames[2]:
			recognitionJSON = `{"confidence":"high","item_type":"extra","title":"Lady Gaga Music Video","extra_scope":"movie","extra_category":"other"}`
		}
		id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
			DiscKey: "movie-disc", MediaType: "bluray", Mode: "batch",
			ItemType: "unknown", Title: name, SourcePath: filepath.Join("stage", name),
			RecognitionJSON: recognitionJSON,
		})
		if err != nil {
			t.Fatal(err)
		}
		movieIDs = append(movieIDs, id)
	}
	movieBody, err := json.Marshal(map[string]any{
		"disc_key": "movie-disc", "item_type": "movie", "title": "Test Movie",
		"year": 2024, "primary_job_id": movieIDs[0], "extra_category": "featurette",
		"extra_titles":     map[string]string{strconv.FormatInt(movieIDs[1], 10): "Making Of"},
		"extra_categories": map[string]string{strconv.FormatInt(movieIDs[1], 10): "behindthescenes"},
	})
	if err != nil {
		t.Fatal(err)
	}
	movieRequest := httptest.NewRequest(http.MethodPatch, "/api/discs/mapping", bytes.NewReader(movieBody))
	movieResponse := httptest.NewRecorder()
	handler.ServeHTTP(movieResponse, movieRequest)
	if movieResponse.Code != http.StatusOK {
		t.Fatalf("movie mapping status = %d: %s", movieResponse.Code, movieResponse.Body.String())
	}

	jobs, err := st.ListDiscJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantSeries := map[string]string{
		"episode02.mkv": filepath.Join(seriesDir, "Test Series", "Season 02", "Test Series - S02E02.mkv"),
		"episode03.mkv": filepath.Join(seriesDir, "Test Series", "Season 02", "Test Series - S02E03.mkv"),
		"episode10.mkv": filepath.Join(seriesDir, "Test Series", "Season 02", "Test Series - S02E10.mkv"),
	}
	for _, job := range jobs {
		if episodeIDs[job.ID] {
			filename := filepath.Base(job.SourcePath)
			if job.DestPath != wantSeries[filename] {
				t.Errorf("%s destination = %q, want %q", filename, job.DestPath, wantSeries[filename])
			}
			if job.Title != "" {
				t.Errorf("%s episode title = %q, want optional empty title", filename, job.Title)
			}
		}
		if job.ID == movieIDs[0] {
			want := filepath.Join(moviesDir, "Test Movie (2024)", "Test Movie (2024).mkv")
			if job.DestPath != want || job.ItemType != "movie" {
				t.Errorf("primary movie mapping = (%q, %q), want (%q, movie)", job.DestPath, job.ItemType, want)
			}
		}
		if job.ID == movieIDs[1] {
			want := filepath.Join(moviesDir, "Test Movie (2024)", "Making Of-behindthescenes.mkv")
			if job.DestPath != want || job.ItemType != "extra" || job.Title != "Making Of" {
				t.Errorf("movie extra mapping = (%q, %q, %q), want (%q, extra, Making Of)",
					job.DestPath, job.ItemType, job.Title, want)
			}
		}
		if job.ID == movieIDs[2] {
			want := filepath.Join(moviesDir, "Test Movie (2024)", "Lady Gaga Music Video-other.mkv")
			if job.DestPath != want || job.ItemType != "extra" || job.ExtraCategory != "other" {
				t.Errorf("recognized movie extra mapping = (%q, %q), want (%q, other)",
					job.DestPath, job.ExtraCategory, want)
			}
		}
	}

	statusRequest := httptest.NewRequest(http.MethodGet, "/api/discs", nil)
	statusResponse := httptest.NewRecorder()
	handler.ServeHTTP(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK {
		t.Fatalf("disc status = %d: %s", statusResponse.Code, statusResponse.Body.String())
	}
	var status struct {
		Jobs []discJobResponse `json:"jobs"`
	}
	if err := json.Unmarshal(statusResponse.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	for _, job := range status.Jobs {
		if filepath.Ext(job.SourceFilename) != ".mkv" {
			t.Errorf("source filename = %q, expected transmitted filename", job.SourceFilename)
		}
		if job.DestinationFilename == "" {
			t.Errorf("job %d has no mapped destination filename", job.ID)
		}
		if job.ID == movieIDs[0] && string(job.Recognition) !=
			`{"confidence":"high","item_type":"movie","title":"Test Movie","year":2024}` {
			t.Errorf("job %d recognition = %s", job.ID, job.Recognition)
		}
	}
}

func TestDiscGroupMappingPersistsExcludedFiles(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	moviesDir := filepath.Join(t.TempDir(), "Movies")
	handler, err := New(st, nil, catalog.EnqueueConfig{MoviesDir: moviesDir}).
		Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, name := range []string{"feature.mkv", "main.mkv"} {
		id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
			DiscKey: "excluded-disc", MediaType: "bluray", Mode: "batch",
			ItemType: "unknown", SourcePath: filepath.Join(t.TempDir(), name),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}

	body, err := json.Marshal(map[string]any{
		"disc_key": "excluded-disc", "item_type": "movie", "title": "Test Movie",
		"primary_job_id": ids[1], "excluded_job_ids": []int64{ids[0]},
	})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPatch, "/api/discs/mapping", bytes.NewReader(body)))
	if response.Code != http.StatusOK {
		t.Fatalf("mapping status = %d: %s", response.Code, response.Body.String())
	}

	status := httptest.NewRecorder()
	handler.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "/api/discs", nil))
	if status.Code != http.StatusOK {
		t.Fatalf("disc status = %d: %s", status.Code, status.Body.String())
	}
	var result struct {
		Jobs []discJobResponse `json:"jobs"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	for _, job := range result.Jobs {
		if job.ID == ids[0] && (!job.Excluded || job.ItemType != "unknown" || job.DestinationFilename != "") {
			t.Errorf("excluded file response = %+v", job)
		}
		if job.ID == ids[1] && (job.Excluded || job.ItemType != "movie") {
			t.Errorf("primary file response = %+v", job)
		}
	}
}

func TestTransferredDiscManifestCanBeRereadAndReassigned(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	st, err := store.Open(filepath.Join(stateDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	stagingDir := filepath.Join(stateDir, "Discs")
	manifestDir := filepath.Join(stagingDir, "Old Disc-staged-1")
	if err := os.MkdirAll(manifestDir, 0o700); err != nil {
		t.Fatal(err)
	}
	moviesDir := filepath.Join(stateDir, "Movies")
	oldDestination := filepath.Join(moviesDir, "Old Movie (2020)", "Old Movie (2020).mkv")
	if err := os.MkdirAll(filepath.Dir(oldDestination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldDestination, []byte("transferred media"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(manifestDir, disc.DiscManifestFilename)
	if err := disc.WriteDiscManifest(manifestPath, disc.DiscManifest{
		Version: 1, DiscKey: "reassign-disc", DriveID: "E:",
		MediaType: "bluray", VolumeName: "Old Disc",
		Files: []disc.DiscManifestFile{{
			OriginalFilename: "original-title.mkv", OriginalTitle: "Original title",
			StagedFilename: "Old Disc_t00.mkv", SizeBytes: int64(len("transferred media")),
			CurrentLocation: oldDestination, DestinationPath: oldDestination,
			TransferStatus: "transferred",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	jobID, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "reassign-disc", MediaType: "bluray", Mode: "batch",
		ItemType: "movie", Title: "Old Movie", Year: 2020,
		ManifestPath: manifestPath,
		SourcePath:   filepath.Join(manifestDir, "Old Disc_t00.mkv"),
		DestPath:     oldDestination, TotalBytes: int64(len("transferred media")),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx,
		`UPDATE disc_jobs SET status='completed',phase='completed' WHERE id=?`, jobID); err != nil {
		t.Fatal(err)
	}

	server := New(st, nil, catalog.EnqueueConfig{MoviesDir: moviesDir})
	server.SetDiscConfig(true, "", stagingDir)
	handler, err := server.Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}
	reread := httptest.NewRecorder()
	handler.ServeHTTP(reread, httptest.NewRequest(
		http.MethodPost, "/api/discs/transferred/re-read",
		bytes.NewBufferString(`{"disc_key":"reassign-disc"}`),
	))
	if reread.Code != http.StatusOK {
		t.Fatalf("re-read status = %d: %s", reread.Code, reread.Body.String())
	}
	var readResult struct {
		Files []discManifestFileResponse `json:"files"`
	}
	if err := json.Unmarshal(reread.Body.Bytes(), &readResult); err != nil {
		t.Fatal(err)
	}
	if len(readResult.Files) != 1 || readResult.Files[0].OriginalFilename != "original-title.mkv" ||
		readResult.Files[0].CurrentLocation != oldDestination {
		t.Fatalf("re-read manifest files = %+v", readResult.Files)
	}

	mappingBody, err := json.Marshal(map[string]any{
		"disc_key": "reassign-disc", "item_type": "movie", "title": "New Movie",
		"year": 2025, "primary_job_id": jobID, "job_ids": []int64{jobID},
	})
	if err != nil {
		t.Fatal(err)
	}
	reassign := httptest.NewRecorder()
	handler.ServeHTTP(reassign, httptest.NewRequest(
		http.MethodPatch, "/api/discs/transferred/mapping", bytes.NewReader(mappingBody),
	))
	if reassign.Code != http.StatusOK {
		t.Fatalf("reassign status = %d: %s", reassign.Code, reassign.Body.String())
	}
	job, err := st.GetDiscJob(ctx, jobID)
	if err != nil {
		t.Fatal(err)
	}
	newDestination := filepath.Join(moviesDir, "New Movie (2025)", "New Movie (2025).mkv")
	if job.Status != "pending" || job.SourcePath != oldDestination || job.DestPath != newDestination {
		t.Fatalf("reassigned job = %+v", job)
	}
	worker := &disc.Worker{Store: st, MoviesDir: moviesDir}
	if err := os.MkdirAll(filepath.Dir(newDestination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newDestination, []byte("different content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := worker.ProcessOne(ctx); err == nil {
		t.Fatal("worker unexpectedly overwrote a conflicting destination")
	}
	job, err = st.GetDiscJob(ctx, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "failed" {
		t.Fatalf("failed reassignment status = %q", job.Status)
	}
	var status struct {
		Jobs []discJobResponse `json:"jobs"`
	}
	statusResponse := httptest.NewRecorder()
	handler.ServeHTTP(statusResponse, httptest.NewRequest(http.MethodGet, "/api/discs", nil))
	if statusResponse.Code != http.StatusOK {
		t.Fatalf("disc status = %d: %s", statusResponse.Code, statusResponse.Body.String())
	}
	if err := json.Unmarshal(statusResponse.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if len(status.Jobs) != 1 || !status.Jobs[0].ManifestReassignable {
		t.Fatalf("failed reassignment status response = %+v", status.Jobs)
	}
	failedReread := httptest.NewRecorder()
	handler.ServeHTTP(failedReread, httptest.NewRequest(
		http.MethodPost, "/api/discs/transferred/re-read",
		bytes.NewBufferString(`{"disc_key":"reassign-disc"}`),
	))
	if failedReread.Code != http.StatusOK {
		t.Fatalf("failed reassignment re-read status = %d: %s", failedReread.Code, failedReread.Body.String())
	}
	correctedBody, err := json.Marshal(map[string]any{
		"disc_key": "reassign-disc", "item_type": "movie", "title": "Final Movie",
		"year": 2026, "primary_job_id": jobID, "job_ids": []int64{jobID},
	})
	if err != nil {
		t.Fatal(err)
	}
	corrected := httptest.NewRecorder()
	handler.ServeHTTP(corrected, httptest.NewRequest(
		http.MethodPatch, "/api/discs/transferred/mapping", bytes.NewReader(correctedBody),
	))
	if corrected.Code != http.StatusOK {
		t.Fatalf("correct failed reassignment status = %d: %s", corrected.Code, corrected.Body.String())
	}
	newDestination = filepath.Join(moviesDir, "Final Movie (2026)", "Final Movie (2026).mkv")
	if err := worker.ProcessOne(ctx); err != nil {
		t.Fatal(err)
	}
	job, err = st.GetDiscJob(ctx, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != "completed" || job.DestPath != newDestination {
		t.Fatalf("completed reassignment = %+v", job)
	}
	if _, err := os.Stat(oldDestination); !os.IsNotExist(err) {
		t.Fatalf("old destination still exists or stat failed: %v", err)
	}
	if _, err := os.Stat(newDestination); err != nil {
		t.Fatalf("new destination is missing: %v", err)
	}
	manifest, err := disc.ReadDiscManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Files[0].CurrentLocation != newDestination ||
		manifest.Files[0].Mapping.Title != "Final Movie" ||
		manifest.Files[0].TransferStatus != "transferred" {
		t.Fatalf("updated manifest = %+v", manifest.Files[0])
	}
}

func TestDiscEpisodeNumbersRequireExplicitFilenameEvidence(t *testing.T) {
	jobs := []store.DiscJobRow{
		{ID: 1, SourcePath: `C:\staging\D4_t03.mkv`},
		{ID: 2, SourcePath: `C:\staging\D5_t04.mkv`},
		{ID: 3, SourcePath: `C:\staging\E1_t00.mkv`},
		{ID: 4, SourcePath: `C:\staging\E1_t01.mkv`},
		{ID: 5, SourcePath: `C:\staging\E1_t05.mkv`},
	}
	if got := inferDiscEpisodeNumbers(jobs); got != nil {
		t.Fatalf("MakeMKV title indices were treated as episode numbers: %v", got)
	}

	jobs = []store.DiscJobRow{
		{ID: 1, SourcePath: `C:\staging\Series.S01E10.mkv`},
		{ID: 2, SourcePath: `C:\staging\Series.S01E02.mkv`},
	}
	if got, want := inferDiscEpisodeNumbers(jobs), []int{10, 2}; !reflect.DeepEqual(got, want) {
		t.Fatalf("explicit episode numbers = %v, want %v", got, want)
	}
}

func TestDiscGroupMappingSupportsPerFileEpisodesAndSeriesExtras(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	seriesDir := filepath.Join(t.TempDir(), "Series")
	handler, err := New(st, nil, catalog.EnqueueConfig{SeriesDir: seriesDir}).
		Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}
	episodeID, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "mixed-series-disc", MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", SourcePath: filepath.Join("stage", "Show.S02E04_t00.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}
	extraID, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "mixed-series-disc", MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", SourcePath: filepath.Join("stage", "BehindScenes_t01.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{
		"disc_key": "mixed-series-disc", "item_type": "episode",
		"series_title": "Example Show", "season_number": 2,
		"episode_numbers":        map[int64]int{episodeID: 4},
		"episode_roles":          map[int64]string{episodeID: "episode", extraID: "extra"},
		"episode_titles":         map[int64]string{extraID: "Behind the Scenes"},
		"episode_extra_category": "interview",
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPatch, "/api/discs/mapping", bytes.NewReader(body))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("mapping status = %d: %s", response.Code, response.Body.String())
	}
	episode, err := st.GetDiscJob(ctx, episodeID)
	if err != nil {
		t.Fatal(err)
	}
	if episode.ItemType != "episode" || episode.SeasonNumber != 2 || episode.EpisodeNumber != 4 {
		t.Fatalf("episode mapping = %+v", episode)
	}
	extra, err := st.GetDiscJob(ctx, extraID)
	if err != nil {
		t.Fatal(err)
	}
	wantExtra, err := plex.SeriesExtraPath(seriesDir, "Example Show", 2, "Behind the Scenes", "interview")
	if err != nil {
		t.Fatal(err)
	}
	if extra.ItemType != "extra" || extra.ExtraScope != "series" || extra.DestPath != wantExtra {
		t.Fatalf("series extra mapping = %+v; want destination %q", extra, wantExtra)
	}
}

func TestDiscGroupMappingRejectsMakeMKVTitleIndexAsEpisodeNumber(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	handler, err := New(st, nil, catalog.EnqueueConfig{
		SeriesDir: filepath.Join(t.TempDir(), "Series"),
	}).Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "unidentified-disc", MediaType: "bluray", Mode: "batch",
		ItemType: "unknown", SourcePath: filepath.Join("stage", "title_t00.mkv"),
	}); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"disc_key":"unidentified-disc","item_type":"episode","series_title":"Example Show","season_number":1}`)
	request := httptest.NewRequest(http.MethodPatch, "/api/discs/mapping", bytes.NewReader(body))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("mapping status = %d, want 400: %s", response.Code, response.Body.String())
	}
}
