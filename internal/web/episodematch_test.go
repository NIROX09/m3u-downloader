package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Thiritin/m3u-downloader/internal/catalog"
	"github.com/Thiritin/m3u-downloader/internal/disc"
	"github.com/Thiritin/m3u-downloader/internal/store"
)

type fakeEpisodeMatcher struct {
	report disc.EpisodeMatchReport
	err    error
	called bool
	folder string
	series string
	season int
}

func (m *fakeEpisodeMatcher) Match(
	_ context.Context,
	folder string,
	series string,
	season int,
) (disc.EpisodeMatchReport, error) {
	m.called = true
	m.folder = folder
	m.series = series
	m.season = season
	return m.report, m.err
}

func TestEpisodeMatchHTTPReturnsSuggestionsWithoutMappingJobs(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	staging := t.TempDir()
	discFolder := filepath.Join(staging, "disc-1")
	if err := os.MkdirAll(discFolder, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{"D1_t00.mkv", "D1_t01.mkv"}
	ids := make([]int64, 0, len(names))
	for _, name := range names {
		path := filepath.Join(discFolder, name)
		if err := os.WriteFile(path, []byte("test mkv"), 0o600); err != nil {
			t.Fatal(err)
		}
		id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
			DiscKey: "episode-match-disc", MediaType: "dvd", Mode: "batch",
			ItemType: "unknown", SourcePath: path,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}

	matcher := &fakeEpisodeMatcher{report: disc.EpisodeMatchReport{
		Series: "Example Show", Season: 2,
		Entries: []disc.EpisodeMatchEntry{{
			File: "D1_t00.mkv", Code: "S02E04", Title: "Episode 4",
			SeasonNumber: 2, EpisodeNumber: 4, Confidence: 0.96, AutoApply: true,
			Methods: []string{"visual"}, Reasoning: []string{"title card match"},
		}},
		Unassigned: []disc.EpisodeMatchUnassigned{{
			File: "D1_t01.mkv", Reason: "conflicting evidence",
		}},
	}}
	server := New(st, nil, catalog.EnqueueConfig{})
	server.SetDiscConfig(true, "E:", staging)
	server.SetEpisodeMatcher(matcher)
	handler, err := server.Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/discs/episode-match", strings.NewReader(
		`{"disc_key":"episode-match-disc","series_title":"Example Show","season_number":2}`,
	))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("EpisodeMatch status = %d: %s", response.Code, response.Body.String())
	}
	if !matcher.called || matcher.folder != discFolder || matcher.series != "Example Show" || matcher.season != 2 {
		t.Fatalf("EpisodeMatch call = %+v", matcher)
	}
	var body struct {
		Entries []disc.EpisodeMatchEntry `json:"entries"`
		Message string                   `json:"message"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Entries) != 1 || !body.Entries[0].AutoApply ||
		!strings.Contains(body.Message, "nicht umbenannt") {
		t.Fatalf("response = %+v", body)
	}
	for _, id := range ids {
		job, err := st.GetDiscJob(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status != "pending" || job.Phase != "staged" || job.DestPath != "" || job.RecognitionJSON != "" {
			t.Fatalf("analysis changed disc job %d: %+v", id, job)
		}
	}
}

func TestEpisodeMatchHTTPRejectsPathsOutsideStaging(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	staging := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.mkv")
	if err := os.WriteFile(outside, []byte("test mkv"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "outside-disc", MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", SourcePath: outside,
	}); err != nil {
		t.Fatal(err)
	}
	matcher := &fakeEpisodeMatcher{}
	server := New(st, nil, catalog.EnqueueConfig{})
	server.SetDiscConfig(true, "E:", staging)
	server.SetEpisodeMatcher(matcher)
	handler, err := server.Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/discs/episode-match", strings.NewReader(
		`{"disc_key":"outside-disc","series_title":"Example Show","season_number":2}`,
	))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusConflict || matcher.called {
		t.Fatalf("status = %d, matcher called=%t, body=%s", response.Code, matcher.called, response.Body.String())
	}
}

func TestEpisodeMatchHTTPSurfacesMatcherErrorsAndRequiresConfiguration(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	server := New(st, nil, catalog.EnqueueConfig{})
	handler, err := server.Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/discs/episode-match", strings.NewReader(
		`{"disc_key":"d","series_title":"Example Show","season_number":1}`,
	))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured status = %d, want 503", response.Code)
	}

	staging := t.TempDir()
	discFolder := filepath.Join(staging, "disc")
	if err := os.MkdirAll(discFolder, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(discFolder, "episode.mkv")
	if err := os.WriteFile(source, []byte("test mkv"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDiscJob(context.Background(), store.NewDiscJob{
		DiscKey: "d", MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", SourcePath: source,
	}); err != nil {
		t.Fatal(err)
	}
	matcher := &fakeEpisodeMatcher{err: errors.New("TMDB key missing")}
	server.SetDiscConfig(true, "E:", staging)
	server.SetEpisodeMatcher(matcher)
	request = httptest.NewRequest(http.MethodPost, "/api/discs/episode-match", strings.NewReader(
		`{"disc_key":"d","series_title":"Example Show","season_number":1}`,
	))
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "TMDB key missing") {
		t.Fatalf("matcher error status = %d: %s", response.Code, response.Body.String())
	}
}
