package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/catalog"
	"github.com/Thiritin/m3u-downloader/internal/disc"
	"github.com/Thiritin/m3u-downloader/internal/mediathek"
	"github.com/Thiritin/m3u-downloader/internal/store"
)

func TestJobHTTPActions(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	id, err := st.EnqueueJob(ctx, "vod", 42, "/movies/Test (2024)/Test (2024).mkv")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("MediathekSearchClassificationAndQueue", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()

		apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/query" {
				t.Errorf("upstream request = %s %s", r.Method, r.URL.Path)
			}
			if got := r.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("upstream Content-Type = %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"result":{"results":[{
					"id":"mvw-1","channel":"ARD","topic":"Krimi","title":"Tatort",
					"description":"Beschreibung","timestamp":1730000000,"duration":5400,"size":1000,
					"url_video":"https://example.test/video.mp4"
				}],"queryInfo":{"totalResults":1,"totalRelation":"eq"}},
				"err":null
			}`))
		}))
		defer apiServer.Close()
		client, err := mediathek.NewClient(apiServer.URL+"/api/query", apiServer.Client())
		if err != nil {
			t.Fatal(err)
		}

		root := filepath.Join(t.TempDir(), "Movies")
		server := New(st, nil, catalog.EnqueueConfig{MoviesDir: root})
		server.SetMediathekClient(client)
		handler, err := server.Handler(fstest.MapFS{
			"index.html": &fstest.MapFile{Data: []byte("test")},
		})
		if err != nil {
			t.Fatal(err)
		}

		searchResponse := httptest.NewRecorder()
		handler.ServeHTTP(searchResponse, httptest.NewRequest(http.MethodGet, "/api/mediathek/search?q=Tatort", nil))
		if searchResponse.Code != http.StatusOK {
			t.Fatalf("search status = %d: %s", searchResponse.Code, searchResponse.Body.String())
		}
		var searchBody struct {
			Items []store.MediathekItemRow `json:"items"`
		}
		if err := json.Unmarshal(searchResponse.Body.Bytes(), &searchBody); err != nil {
			t.Fatal(err)
		}
		if len(searchBody.Items) != 1 || searchBody.Items[0].ContentType != "unknown" ||
			searchBody.Items[0].Channel != "ARD" {
			t.Fatalf("search items = %+v", searchBody.Items)
		}
		itemID := searchBody.Items[0].ID

		classifyRequest := httptest.NewRequest(
			http.MethodPost,
			"/api/mediathek/items/"+strconv.FormatInt(itemID, 10)+"/classification",
			strings.NewReader(`{"content_type":"movie"}`),
		)
		classifyRequest.Header.Set("Content-Type", "application/json")
		classifyResponse := httptest.NewRecorder()
		handler.ServeHTTP(classifyResponse, classifyRequest)
		if classifyResponse.Code != http.StatusOK {
			t.Fatalf("classify status = %d: %s", classifyResponse.Code, classifyResponse.Body.String())
		}

		queueRequest := httptest.NewRequest(
			http.MethodPost, "/api/mediathek/queue", strings.NewReader(`{"id":`+strconv.FormatInt(itemID, 10)+`}`),
		)
		queueRequest.Header.Set("Content-Type", "application/json")
		queueResponse := httptest.NewRecorder()
		handler.ServeHTTP(queueResponse, queueRequest)
		if queueResponse.Code != http.StatusOK {
			t.Fatalf("queue status = %d: %s", queueResponse.Code, queueResponse.Body.String())
		}
		jobs, err := st.ListJobs(context.Background(), "pending")
		if err != nil {
			t.Fatal(err)
		}
		if len(jobs) != 1 || jobs[0].Source != store.SourceMediathek || jobs[0].ContentType != "movie" {
			t.Fatalf("queued jobs = %+v", jobs)
		}
		if got, want := jobs[0].DestPath, filepath.Join(root, "Tatort", "Tatort.mkv"); got != want {
			t.Errorf("destination = %q, want %q", got, want)
		}
		jobsResponse := httptest.NewRecorder()
		handler.ServeHTTP(jobsResponse, httptest.NewRequest(http.MethodGet, "/api/jobs", nil))
		if jobsResponse.Code != http.StatusOK {
			t.Fatalf("GET /api/jobs status = %d: %s", jobsResponse.Code, jobsResponse.Body.String())
		}
		var queueBody struct {
			Jobs []struct {
				Channel string `json:"channel"`
			} `json:"jobs"`
		}
		if err := json.Unmarshal(jobsResponse.Body.Bytes(), &queueBody); err != nil {
			t.Fatal(err)
		}
		if len(queueBody.Jobs) != 1 || queueBody.Jobs[0].Channel != "ARD" {
			t.Fatalf("queue channel = %+v, want ARD", queueBody.Jobs)
		}
		refreshResponse := httptest.NewRecorder()
		handler.ServeHTTP(refreshResponse, httptest.NewRequest(
			http.MethodGet, "/api/mediathek/search?q=Tatort", nil,
		))
		if refreshResponse.Code != http.StatusOK {
			t.Fatalf("refreshed search status = %d: %s", refreshResponse.Code, refreshResponse.Body.String())
		}
		var refreshed struct {
			Items []store.MediathekItemRow `json:"items"`
		}
		if err := json.Unmarshal(refreshResponse.Body.Bytes(), &refreshed); err != nil {
			t.Fatal(err)
		}
		if len(refreshed.Items) != 1 || refreshed.Items[0].JobStatus != "pending" {
			t.Fatalf("refreshed item status = %+v, want pending", refreshed.Items)
		}
	})

	t.Run("MediathekQueueRejectsUnknownType", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := st.UpsertMediathekItems(context.Background(), []store.MediathekItemRow{{
			ExternalKey: "unknown", ContentType: "unknown", Title: "Unklar",
		}}); err != nil {
			t.Fatal(err)
		}
		items, _, err := st.ListMediathekItems(context.Background(), "", "unknown", 10, 0)
		if err != nil || len(items) != 1 {
			t.Fatalf("items = %d, err=%v", len(items), err)
		}
		server := New(st, nil, catalog.EnqueueConfig{MoviesDir: t.TempDir()})
		handler, err := server.Handler(fstest.MapFS{
			"index.html": &fstest.MapFile{Data: []byte("test")},
		})
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(
			http.MethodPost, "/api/mediathek/queue", strings.NewReader(`{"id":`+strconv.FormatInt(items[0].ID, 10)+`}`),
		)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusConflict {
			t.Fatalf("queue status = %d, want conflict: %s", response.Code, response.Body.String())
		}
	})

	t.Run("MediathekSearchDisabledReturnsServiceUnavailable", func(t *testing.T) {
		st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		server := New(st, nil, catalog.EnqueueConfig{})
		handler, err := server.Handler(fstest.MapFS{
			"index.html": &fstest.MapFile{Data: []byte("test")},
		})
		if err != nil {
			t.Fatal(err)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/mediathek/search?q=Test", nil))
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("search status = %d, want service unavailable", response.Code)
		}
	})

	server := New(st, nil, catalog.EnqueueConfig{})
	handler, err := server.Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("test")},
	})
	if err != nil {
		t.Fatal(err)
	}

	listResponse := httptest.NewRecorder()
	handler.ServeHTTP(listResponse, httptest.NewRequest(http.MethodGet, "/api/jobs", nil))
	if listResponse.Code != http.StatusOK {
		t.Fatalf("GET /api/jobs status = %d", listResponse.Code)
	}
	if !strings.Contains(listResponse.Body.String(), `"status":"pending"`) {
		t.Fatalf("GET /api/jobs body = %s", listResponse.Body.String())
	}

	cancelResponse := httptest.NewRecorder()
	cancelRequest := httptest.NewRequest(http.MethodPost, "/api/jobs/"+strconv.FormatInt(id, 10)+"/cancel", nil)
	cancelRequest.SetPathValue("id", strconv.FormatInt(id, 10))
	handler.ServeHTTP(cancelResponse, cancelRequest)
	if cancelResponse.Code != http.StatusOK {
		t.Fatalf("cancel status = %d: %s", cancelResponse.Code, cancelResponse.Body.String())
	}

	deleteResponse := httptest.NewRecorder()
	deleteRequest := httptest.NewRequest(http.MethodDelete, "/api/jobs/"+strconv.FormatInt(id, 10), nil)
	deleteRequest.SetPathValue("id", strconv.FormatInt(id, 10))
	handler.ServeHTTP(deleteResponse, deleteRequest)
	if deleteResponse.Code != http.StatusOK {
		t.Fatalf("delete status = %d: %s", deleteResponse.Code, deleteResponse.Body.String())
	}

	failedID, err := st.EnqueueJob(ctx, "vod", 43, "/movies/Retry (2024)/Retry (2024).mkv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimNext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.FailJob(ctx, failedID, "test error"); err != nil {
		t.Fatal(err)
	}

	retryResponse := httptest.NewRecorder()
	retryRequest := httptest.NewRequest(http.MethodPost, "/api/jobs/"+strconv.FormatInt(failedID, 10)+"/retry", nil)
	retryRequest.SetPathValue("id", strconv.FormatInt(failedID, 10))
	handler.ServeHTTP(retryResponse, retryRequest)
	if retryResponse.Code != http.StatusOK {
		t.Fatalf("retry status = %d: %s", retryResponse.Code, retryResponse.Body.String())
	}

	cancelledID, err := st.EnqueueJob(ctx, "vod", 44, "/movies/Cancelled (2024)/Cancelled (2024).mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CancelJob(ctx, cancelledID); err != nil {
		t.Fatal(err)
	}

	cancelledRetryResponse := httptest.NewRecorder()
	cancelledRetryRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/jobs/"+strconv.FormatInt(cancelledID, 10)+"/retry",
		nil,
	)
	cancelledRetryRequest.SetPathValue("id", strconv.FormatInt(cancelledID, 10))
	handler.ServeHTTP(cancelledRetryResponse, cancelledRetryRequest)
	if cancelledRetryResponse.Code != http.StatusOK {
		t.Fatalf("cancelled retry status = %d: %s",
			cancelledRetryResponse.Code,
			cancelledRetryResponse.Body.String())
	}
}

func TestMediathekFailedRedownloadHTTPRequiresConfirmation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	completedID, err := st.EnqueueSourceJob(ctx, store.SourceMediathek, "vod", 602, "movie", "/movies/Film.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteJob(ctx, completedID); err != nil {
		t.Fatal(err)
	}
	failedID, err := st.EnqueueSourceJob(ctx, store.SourceMediathek, "vod", 602, "movie", "/movies/Film.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FailJob(ctx, failedID, "destination already exists: /movies/Film.mkv"); err != nil {
		t.Fatal(err)
	}
	handler, err := New(st, nil, catalog.EnqueueConfig{}).Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("test")},
	})
	if err != nil {
		t.Fatal(err)
	}

	failedResponse := httptest.NewRecorder()
	handler.ServeHTTP(failedResponse, httptest.NewRequest(http.MethodGet, "/api/jobs?status=failed", nil))
	var failedJobs struct {
		Jobs []struct {
			HasCompletedDownload bool `json:"has_completed_download"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(failedResponse.Body.Bytes(), &failedJobs); err != nil {
		t.Fatal(err)
	}
	if failedResponse.Code != http.StatusOK || len(failedJobs.Jobs) != 1 || !failedJobs.Jobs[0].HasCompletedDownload {
		t.Fatalf("failed job response = %d, %+v", failedResponse.Code, failedJobs)
	}

	request := httptest.NewRequest(http.MethodPost,
		"/api/jobs/"+strconv.FormatInt(failedID, 10)+"/request-redownload", nil)
	request.SetPathValue("id", strconv.FormatInt(failedID, 10))
	requestResponse := httptest.NewRecorder()
	handler.ServeHTTP(requestResponse, request)
	if requestResponse.Code != http.StatusOK {
		t.Fatalf("request re-download status = %d: %s", requestResponse.Code, requestResponse.Body.String())
	}
	job, err := st.ListJobs(ctx, "pending")
	if err != nil || len(job) != 1 || job[0].ID != failedID ||
		job[0].Phase != "awaiting_confirmation" || job[0].OverwriteAllowed {
		t.Fatalf("unconfirmed re-download = %+v, err=%v", job, err)
	}

	confirm := httptest.NewRequest(http.MethodPost,
		"/api/jobs/"+strconv.FormatInt(failedID, 10)+"/confirm-redownload", nil)
	confirm.SetPathValue("id", strconv.FormatInt(failedID, 10))
	confirmResponse := httptest.NewRecorder()
	handler.ServeHTTP(confirmResponse, confirm)
	if confirmResponse.Code != http.StatusOK {
		t.Fatalf("confirm re-download status = %d: %s", confirmResponse.Code, confirmResponse.Body.String())
	}
	job, err = st.ListJobs(ctx, "pending")
	if err != nil || len(job) != 1 || !job[0].OverwriteAllowed {
		t.Fatalf("confirmed re-download = %+v, err=%v", job, err)
	}
}

func TestQueueCleanupHTTPRoutes(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	items := []store.MediathekItemRow{
		{ExternalKey: "cleanup-s1-pending", ContentType: "unknown", Title: "Episode 1"},
		{ExternalKey: "cleanup-s1-completed", ContentType: "unknown", Title: "Episode 2"},
		{ExternalKey: "cleanup-s2-pending", ContentType: "unknown", Title: "Episode 3"},
	}
	if err := st.UpsertMediathekItems(ctx, items); err != nil {
		t.Fatal(err)
	}
	jobIDs := make(map[string]int64, len(items))
	for index, item := range items {
		stored, err := st.GetMediathekItemByExternalKey(ctx, item.ExternalKey)
		if err != nil || stored == nil {
			t.Fatalf("load item %q = %+v, err=%v", item.ExternalKey, stored, err)
		}
		season, episode := 1, index+1
		if index == 2 {
			season = 2
		}
		if err := st.SetMediathekMapping(ctx, stored.ID, "series_episode", "Testserie", &season, &episode); err != nil {
			t.Fatal(err)
		}
		id, err := st.EnqueueMediathekItem(ctx, stored.ID, filepath.Join(t.TempDir(), item.ExternalKey+".mkv"))
		if err != nil {
			t.Fatal(err)
		}
		jobIDs[item.ExternalKey] = id
	}
	if err := st.CompleteJob(ctx, jobIDs["cleanup-s1-completed"]); err != nil {
		t.Fatal(err)
	}
	iptvID, err := st.EnqueueJob(ctx, "vod", 442, filepath.Join(t.TempDir(), "completed.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteJob(ctx, iptvID); err != nil {
		t.Fatal(err)
	}

	handler, err := New(st, nil, catalog.EnqueueConfig{}).Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("test")},
	})
	if err != nil {
		t.Fatal(err)
	}

	seasonResponse := httptest.NewRecorder()
	handler.ServeHTTP(seasonResponse, httptest.NewRequest(
		http.MethodDelete, "/api/mediathek/queue/season?series_title=Testserie&season=1", nil,
	))
	var seasonResult struct {
		RemovedCount int `json:"removed_count"`
	}
	if err := json.Unmarshal(seasonResponse.Body.Bytes(), &seasonResult); err != nil {
		t.Fatal(err)
	}
	if seasonResponse.Code != http.StatusOK || seasonResult.RemovedCount != 1 {
		t.Fatalf("Mediathek season removal = %d, %+v", seasonResponse.Code, seasonResult)
	}

	seriesResponse := httptest.NewRecorder()
	handler.ServeHTTP(seriesResponse, httptest.NewRequest(
		http.MethodDelete, "/api/mediathek/queue/series?series_title=Testserie", nil,
	))
	var seriesResult struct {
		RemovedCount int `json:"removed_count"`
	}
	if err := json.Unmarshal(seriesResponse.Body.Bytes(), &seriesResult); err != nil {
		t.Fatal(err)
	}
	if seriesResponse.Code != http.StatusOK || seriesResult.RemovedCount != 1 {
		t.Fatalf("Mediathek series removal = %d, %+v", seriesResponse.Code, seriesResult)
	}

	completedResponse := httptest.NewRecorder()
	handler.ServeHTTP(completedResponse, httptest.NewRequest(http.MethodDelete, "/api/jobs/completed", nil))
	var completedResult struct {
		DeletedCount int `json:"deleted_count"`
	}
	if err := json.Unmarshal(completedResponse.Body.Bytes(), &completedResult); err != nil {
		t.Fatal(err)
	}
	if completedResponse.Code != http.StatusOK || completedResult.DeletedCount != 2 {
		t.Fatalf("completed job deletion = %d, %+v", completedResponse.Code, completedResult)
	}
}

func TestMediathekSubscriptionRoutes(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	airedAt := time.Now().Add(time.Hour).Unix()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(fmt.Appendf(nil, `{
			"result":{"results":[{
				"id":"subscription-episode","channel":"ARD","topic":"Meine Sendung",
				"title":"Neue Folge","timestamp":%d,
				"url_video":"https://example.test/episode.mp4"
			}],"queryInfo":{"totalResults":1}},
			"err":null
		}`, airedAt))
	}))
	defer api.Close()
	client, err := mediathek.NewClient(api.URL, api.Client())
	if err != nil {
		t.Fatal(err)
	}
	seriesDir := filepath.Join(t.TempDir(), "Series")
	server := New(st, nil, catalog.EnqueueConfig{SeriesDir: seriesDir})
	server.SetMediathekClient(client)
	server.SetMediathekSynchronizer(&mediathek.Synchronizer{
		Client: client, Store: st, SeriesDir: seriesDir,
	})
	handler, err := server.Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("test")},
	})
	if err != nil {
		t.Fatal(err)
	}

	createRequest := httptest.NewRequest(http.MethodPost, "/api/mediathek/subscriptions",
		strings.NewReader(`{"series_title":"Meine Sendung","channel":"ARD","topic":"Meine Sendung"}`))
	createResponse := httptest.NewRecorder()
	handler.ServeHTTP(createResponse, createRequest)
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("create subscription status = %d: %s", createResponse.Code, createResponse.Body.String())
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(createResponse.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID < 1 {
		t.Fatalf("created subscription id = %d", created.ID)
	}

	syncResponse := httptest.NewRecorder()
	handler.ServeHTTP(syncResponse, httptest.NewRequest(http.MethodPost, "/api/mediathek/sync", nil))
	if syncResponse.Code != http.StatusOK {
		t.Fatalf("sync status = %d: %s", syncResponse.Code, syncResponse.Body.String())
	}
	jobs, err := st.ListJobs(context.Background(), "pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Source != store.SourceMediathek ||
		jobs[0].ContentType != "series_episode" {
		t.Fatalf("subscription jobs = %+v", jobs)
	}

	deleteRequest := httptest.NewRequest(
		http.MethodDelete, "/api/mediathek/subscriptions/"+strconv.FormatInt(created.ID, 10), nil,
	)
	deleteRequest.SetPathValue("id", strconv.FormatInt(created.ID, 10))
	deleteResponse := httptest.NewRecorder()
	handler.ServeHTTP(deleteResponse, deleteRequest)
	if deleteResponse.Code != http.StatusOK {
		t.Fatalf("delete subscription status = %d: %s", deleteResponse.Code, deleteResponse.Body.String())
	}
}

func TestDiscStatusAndModeHTTP(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	sourcePath := filepath.Join(t.TempDir(), "private", "staged.mkv")
	if _, err := st.CreateDiscJob(context.Background(), store.NewDiscJob{
		DiscKey: "test-disc", MediaType: "dvd", Mode: "batch",
		ItemType: "extra", Title: "Behind the Scenes", SourcePath: sourcePath,
	}); err != nil {
		t.Fatal(err)
	}

	server, err := New(st, nil, catalog.EnqueueConfig{}).Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("test")},
	})
	if err != nil {
		t.Fatal(err)
	}

	get := httptest.NewRecorder()
	server.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/discs", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET /api/discs status = %d: %s", get.Code, get.Body.String())
	}
	var status struct {
		Mode            string `json:"mode"`
		ReaderAvailable bool   `json:"reader_available"`
		DriveState      string `json:"drive_state"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Mode != "batch" || status.ReaderAvailable || status.DriveState != "reader_unavailable" {
		t.Fatalf("disc status = %+v", status)
	}
	if strings.Contains(get.Body.String(), sourcePath) {
		t.Fatalf("disc API exposed local staging path: %s", get.Body.String())
	}

	setMode := httptest.NewRecorder()
	server.ServeHTTP(setMode, httptest.NewRequest(
		http.MethodPost,
		"/api/discs/mode",
		strings.NewReader(`{"mode":"quick"}`),
	))
	if setMode.Code != http.StatusOK {
		t.Fatalf("POST /api/discs/mode status = %d: %s", setMode.Code, setMode.Body.String())
	}

	invalidMode := httptest.NewRecorder()
	server.ServeHTTP(invalidMode, httptest.NewRequest(
		http.MethodPost,
		"/api/discs/mode",
		strings.NewReader(`{"mode":"unrestricted"}`),
	))
	if invalidMode.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode status = %d, want %d", invalidMode.Code, http.StatusBadRequest)
	}
}

type discStatusReader struct {
	drives []disc.Drive
	err    error
}

func (r discStatusReader) ListDrives(context.Context) ([]disc.Drive, error) {
	return r.drives, r.err
}

func (discStatusReader) Inspect(context.Context, disc.Drive) (disc.ReadResult, error) {
	return disc.ReadResult{}, disc.ErrReadUnavailable
}

func (discStatusReader) Read(context.Context, disc.Drive, string, disc.ProgressFunc) (disc.ReadResult, error) {
	return disc.ReadResult{}, disc.ErrReadUnavailable
}

func TestDiscStatusReportsDetectedMedia(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	server := New(st, nil, catalog.EnqueueConfig{})
	stagingDir := filepath.Join(t.TempDir(), "Discs")
	server.SetDiscConfig(true, "D:", stagingDir)
	server.SetDiscReader(discStatusReader{
		drives: []disc.Drive{{ID: "D:", Name: "Optical Drive", MediaPresent: true, VolumeName: "CHICAGO_FIRE"}},
	})
	handler, err := server.Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discs", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/discs status = %d: %s", response.Code, response.Body.String())
	}
	var body struct {
		DriveState        string             `json:"drive_state"`
		ReaderAvailable   bool               `json:"reader_available"`
		Drives            []disc.Drive       `json:"drives"`
		StagingSpace      *disc.StorageSpace `json:"staging_space"`
		StagingSpaceError string             `json:"staging_space_error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.DriveState != "media_detected" || !body.ReaderAvailable ||
		len(body.Drives) != 1 || body.Drives[0].VolumeName != "CHICAGO_FIRE" {
		t.Fatalf("disc status = %+v", body)
	}
	if body.StagingSpace == nil || body.StagingSpace.TotalBytes == 0 ||
		body.StagingSpace.FreeBytes == 0 || body.StagingSpaceError != "" {
		t.Fatalf("staging space = %+v, error = %q", body.StagingSpace, body.StagingSpaceError)
	}
	if _, err := os.Stat(stagingDir); !os.IsNotExist(err) {
		t.Fatalf("status request created staging directory: stat err = %v", err)
	}
}

func TestCanReadNextDisc(t *testing.T) {
	tests := []struct {
		name       string
		configured bool
		drives     []disc.Drive
		jobs       []store.DiscJobRow
		want       bool
	}{
		{
			name:       "empty configured drive",
			configured: true,
			drives:     []disc.Drive{{ID: "D:"}},
			want:       true,
		},
		{
			name:   "drive not configured",
			drives: []disc.Drive{{ID: "D:"}},
			want:   false,
		},
		{
			name:       "disc still inserted",
			configured: true,
			drives:     []disc.Drive{{ID: "D:", MediaPresent: true}},
			want:       false,
		},
		{
			name:       "quick job pending",
			configured: true,
			drives:     []disc.Drive{{ID: "D:"}},
			jobs:       []store.DiscJobRow{{Mode: "quick", Status: "pending"}},
			want:       false,
		},
		{
			name:       "batch work does not block drive",
			configured: true,
			drives:     []disc.Drive{{ID: "D:"}},
			jobs:       []store.DiscJobRow{{Mode: "batch", Status: "active"}},
			want:       true,
		},
		{
			name:       "completed quick job releases drive",
			configured: true,
			drives:     []disc.Drive{{ID: "D:"}},
			jobs:       []store.DiscJobRow{{Mode: "quick", Status: "completed"}},
			want:       true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := canReadNextDisc(test.configured, test.drives, test.jobs)
			if got != test.want {
				t.Fatalf("canReadNextDisc() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestDiscStatusReadyForNextDisc(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	server := New(st, nil, catalog.EnqueueConfig{})
	server.SetDiscConfig(true, "D:", filepath.Join(t.TempDir(), "Discs"))
	server.SetDiscReader(discStatusReader{
		drives: []disc.Drive{{ID: "D:", Name: "Optical Drive"}},
	})
	handler, err := server.Handler(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
	if err != nil {
		t.Fatal(err)
	}
	getReady := func() bool {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/discs", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("GET /api/discs status = %d: %s", response.Code, response.Body.String())
		}
		var body struct {
			ReadyForNext bool `json:"ready_for_next"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.ReadyForNext
	}
	if !getReady() {
		t.Fatal("empty configured drive should be ready for the next disc")
	}
	if _, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "quick-pending", MediaType: "dvd", Mode: "quick",
		ItemType: "unknown", Title: "Quick title",
		SourcePath: filepath.Join(t.TempDir(), "staged.mkv"),
	}); err != nil {
		t.Fatal(err)
	}
	if getReady() {
		t.Fatal("pending quick-mode work should keep the drive unavailable")
	}
}

func TestDiscJobMappingAndActionsHTTP(t *testing.T) {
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

	type mappingCase struct {
		name           string
		body           map[string]any
		wantDest       string
		wantExtraScope string
		wantCategory   string
	}
	cases := []mappingCase{
		{
			name:     "movie",
			body:     map[string]any{"item_type": "movie", "title": "The Movie", "year": 2024},
			wantDest: filepath.Join(moviesDir, "The Movie (2024)", "The Movie (2024).mkv"),
		},
		{
			name: "episode",
			body: map[string]any{
				"item_type": "episode", "title": "Pilot",
				"series_title": "Chicago Fire", "season_number": 12, "episode_number": 1,
			},
			wantDest: filepath.Join(seriesDir, "Chicago Fire", "Season 12", "Chicago Fire - S12E01.mkv"),
		},
		{
			name: "movie extra",
			body: map[string]any{
				"item_type": "extra", "title": "Making Of", "parent_title": "The Movie",
				"year": 2024, "extra_scope": "movie", "extra_category": "behindthescenes",
			},
			wantDest:       filepath.Join(moviesDir, "The Movie (2024)", "Making Of-behindthescenes.mkv"),
			wantExtraScope: "movie",
			wantCategory:   "behindthescenes",
		},
		{
			name: "series extra",
			body: map[string]any{
				"item_type": "extra", "title": "Disc Featurette", "series_title": "Chicago Fire",
				"season_number": 12, "extra_scope": "series", "extra_category": "featurette",
			},
			wantDest:       filepath.Join(seriesDir, "Chicago Fire", "Season 12", "Featurettes", "Disc Featurette.mkv"),
			wantExtraScope: "series",
			wantCategory:   "featurette",
		},
		{
			name: "episode extra",
			body: map[string]any{
				"item_type": "extra", "title": "Interview", "series_title": "Chicago Fire",
				"season_number": 12, "episode_number": 1,
				"extra_scope": "series", "extra_category": "interview",
			},
			wantDest:       filepath.Join(seriesDir, "Chicago Fire", "Season 12", "Chicago Fire - S12E01-interview.mkv"),
			wantExtraScope: "series",
			wantCategory:   "interview",
		},
	}
	ids := make([]int64, 0, len(cases))
	for i := range cases {
		id, err := st.CreateDiscJob(ctx, store.NewDiscJob{
			DiscKey: fmt.Sprintf("disc-%d", i), MediaType: "dvd", Mode: "batch",
			ItemType: "unknown", Title: "Disc title",
			SourcePath: filepath.Join(t.TempDir(), fmt.Sprintf("source-%d.mkv", i)),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		body, err := json.Marshal(cases[i].body)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPatch,
			"/api/discs/jobs/"+strconv.FormatInt(id, 10)+"/mapping", strings.NewReader(string(body)))
		request.SetPathValue("id", strconv.FormatInt(id, 10))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s mapping status = %d: %s", cases[i].name, response.Code, response.Body.String())
		}
	}

	jobs, err := st.ListDiscJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i, test := range cases {
		var found *store.DiscJobRow
		for j := range jobs {
			if jobs[j].ID == ids[i] {
				found = &jobs[j]
				break
			}
		}
		if found == nil || found.DestPath != test.wantDest {
			t.Errorf("%s destination = %v, want %q", test.name, found, test.wantDest)
			continue
		}
		if found.ExtraScope != test.wantExtraScope || found.ExtraCategory != test.wantCategory {
			t.Errorf("%s extra mapping = (%q, %q), want (%q, %q)",
				test.name, found.ExtraScope, found.ExtraCategory,
				test.wantExtraScope, test.wantCategory)
		}
	}

	cancelID, err := st.CreateDiscJob(ctx, store.NewDiscJob{
		DiscKey: "cancel-test", MediaType: "dvd", Mode: "batch",
		ItemType: "unknown", Title: "To cancel",
		SourcePath: filepath.Join(t.TempDir(), "cancel.mkv"),
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelRequest := httptest.NewRequest(http.MethodPost,
		"/api/discs/jobs/"+strconv.FormatInt(cancelID, 10)+"/cancel", nil)
	cancelRequest.SetPathValue("id", strconv.FormatInt(cancelID, 10))
	cancelResponse := httptest.NewRecorder()
	handler.ServeHTTP(cancelResponse, cancelRequest)
	if cancelResponse.Code != http.StatusOK {
		t.Fatalf("cancel status = %d: %s", cancelResponse.Code, cancelResponse.Body.String())
	}

	retryRequest := httptest.NewRequest(http.MethodPost,
		"/api/discs/jobs/"+strconv.FormatInt(cancelID, 10)+"/retry", nil)
	retryRequest.SetPathValue("id", strconv.FormatInt(cancelID, 10))
	retryResponse := httptest.NewRecorder()
	handler.ServeHTTP(retryResponse, retryRequest)
	if retryResponse.Code != http.StatusOK {
		t.Fatalf("retry status = %d: %s", retryResponse.Code, retryResponse.Body.String())
	}
}

func TestReorderQueueHTTP(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	first, _ := st.EnqueueJob(ctx, "vod", 1, "/first")
	second, _ := st.EnqueueJob(ctx, "vod", 2, "/second")
	handler := New(st, nil, catalog.EnqueueConfig{})
	server, err := handler.Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("ok")},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"job_ids":[%d,%d]}`, second, first)
	request := httptest.NewRequest(http.MethodPost, "/api/queue/reorder", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("reorder status = %d: %s", response.Code, response.Body.String())
	}
	jobs, err := st.ListJobs(ctx, "pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].ID != second || jobs[1].ID != first {
		t.Fatalf("pending order after reorder = %+v, want [%d %d]", jobs, second, first)
	}
	job, err := st.ClaimNext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if job == nil || job.ID != second {
		t.Fatalf("claimed job = %+v, want ID %d", job, second)
	}
}

func TestDownloadedQueueStatusHTTP(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	movieID, err := st.EnqueueJob(ctx, "vod", 77, "/movies/test.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteJob(ctx, movieID); err != nil {
		t.Fatal(err)
	}

	for _, episode := range []store.EpisodeRow{
		{EpisodeID: 101, SeriesID: 9, SeasonNumber: 1, EpisodeNum: 1},
		{EpisodeID: 102, SeriesID: 9, SeasonNumber: 1, EpisodeNum: 2},
		{EpisodeID: 201, SeriesID: 9, SeasonNumber: 2, EpisodeNum: 1},
	} {
		_, err := st.DB().ExecContext(ctx, `
			INSERT INTO episodes(episode_id,series_id,season_number,episode_num)
			VALUES(?,?,?,?)`,
			episode.EpisodeID, episode.SeriesID, episode.SeasonNumber, episode.EpisodeNum)
		if err != nil {
			t.Fatal(err)
		}
		jobID, err := st.EnqueueEpisodeJob(ctx, "/episodes/test.mkv", episode)
		if err != nil {
			t.Fatal(err)
		}
		if episode.EpisodeID != 102 {
			if err := st.CompleteJob(ctx, jobID); err != nil {
				t.Fatal(err)
			}
		}
	}

	handler, err := New(st, nil, catalog.EnqueueConfig{}).Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("test")},
	})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		path           string
		wantQueued     bool
		wantDownloaded bool
	}{
		{path: "/api/queue/movie?id=77", wantDownloaded: true},
		{path: "/api/queue/episode?id=101", wantDownloaded: true},
		{path: "/api/queue/season?series_id=9&season=1", wantQueued: true},
		{path: "/api/queue/season?series_id=9&season=2", wantDownloaded: true},
	}
	for _, test := range tests {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d: %s", test.path, response.Code, response.Body.String())
		}
		var body struct {
			Queued     bool `json:"queued"`
			Downloaded bool `json:"downloaded"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Queued != test.wantQueued || body.Downloaded != test.wantDownloaded {
			t.Errorf("GET %s returned queued=%t downloaded=%t; want queued=%t downloaded=%t",
				test.path, body.Queued, body.Downloaded, test.wantQueued, test.wantDownloaded)
		}
	}
}

func TestPauseRuleHTTP(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	handler, err := New(st, nil, catalog.EnqueueConfig{}).Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("test")},
	})
	if err != nil {
		t.Fatal(err)
	}
	create := httptest.NewRequest(http.MethodPost, "/api/pauses",
		strings.NewReader(`{"scope":"downloads","mode":"duration","duration_minutes":15}`))
	create.Header.Set("Content-Type", "application/json")
	created := httptest.NewRecorder()
	handler.ServeHTTP(created, create)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", created.Code, created.Body.String())
	}
	if !strings.Contains(created.Body.String(), `"mode":"duration"`) {
		t.Fatalf("create response missing rule: %s", created.Body.String())
	}
	list := httptest.NewRecorder()
	handler.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/pauses", nil))
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"paused_downloads":true`) {
		t.Fatalf("GET /api/pauses = %d: %s", list.Code, list.Body.String())
	}
	var response struct {
		Rule struct {
			ID int64 `json:"id"`
		} `json:"rule"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	deleteRequest := httptest.NewRequest(http.MethodDelete,
		"/api/pauses/"+strconv.FormatInt(response.Rule.ID, 10), nil)
	deleteRequest.SetPathValue("id", strconv.FormatInt(response.Rule.ID, 10))
	deleted := httptest.NewRecorder()
	handler.ServeHTTP(deleted, deleteRequest)
	if deleted.Code != http.StatusOK {
		t.Fatalf("delete status = %d: %s", deleted.Code, deleted.Body.String())
	}
}

func TestMovieCoverMissingMovie(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	server := New(st, nil, catalog.EnqueueConfig{})
	handler, err := server.Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("test")},
	})
	if err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodGet, "/api/cover/movie?id=999999", nil),
	)
	if response.Code != http.StatusNotFound {
		t.Fatalf("cover missing status = %d, want 404", response.Code)
	}
}

func TestEpisodeQueueHTTPActions(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	if err := st.UpsertSeries(ctx, []store.SeriesRow{{
		SeriesID:   100,
		CategoryID: 1,
		Name:       "Test Series",
	}}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceSeasonsAndEpisodes(ctx, 100, []store.SeasonRow{{
		SeriesID:     100,
		SeasonNumber: 1,
		Name:         "Season 1",
	}}, []store.EpisodeRow{
		{EpisodeID: 1001, SeriesID: 100, SeasonNumber: 1, EpisodeNum: 1, Title: "Episode 1"},
		{EpisodeID: 1002, SeriesID: 100, SeasonNumber: 1, EpisodeNum: 2, Title: "Episode 2"},
	}); err != nil {
		t.Fatal(err)
	}

	server := New(st, nil, catalog.EnqueueConfig{
		MoviesDir: t.TempDir(),
		SeriesDir: t.TempDir(),
	})
	handler, err := server.Handler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("test")},
	})
	if err != nil {
		t.Fatal(err)
	}

	episodeResponse := httptest.NewRecorder()
	episodeRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/queue/episode",
		strings.NewReader(`{"series_id":100,"episode_id":1001}`),
	)
	episodeRequest.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(episodeResponse, episodeRequest)
	if episodeResponse.Code != http.StatusAccepted {
		t.Fatalf("episode queue status = %d: %s", episodeResponse.Code, episodeResponse.Body.String())
	}

	statusResponse := httptest.NewRecorder()
	handler.ServeHTTP(
		statusResponse,
		httptest.NewRequest(http.MethodGet, "/api/queue/episode?id=1001", nil),
	)
	if statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"queued":true`) {
		t.Fatalf("episode status = %d: %s", statusResponse.Code, statusResponse.Body.String())
	}

	seasonResponse := httptest.NewRecorder()
	seasonRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/queue/season",
		strings.NewReader(`{"series_id":100,"season":1}`),
	)
	seasonRequest.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(seasonResponse, seasonRequest)
	if seasonResponse.Code != http.StatusAccepted {
		t.Fatalf("season queue status = %d: %s", seasonResponse.Code, seasonResponse.Body.String())
	}
	if !strings.Contains(seasonResponse.Body.String(), `"queued_count":1`) {
		t.Fatalf("season queue body = %s", seasonResponse.Body.String())
	}

	seriesResponse := httptest.NewRecorder()
	seriesRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/queue/series",
		strings.NewReader(`{"series_id":100}`),
	)
	seriesRequest.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(seriesResponse, seriesRequest)
	if seriesResponse.Code != http.StatusAccepted {
		t.Fatalf("series queue status = %d: %s", seriesResponse.Code, seriesResponse.Body.String())
	}
	if !strings.Contains(seriesResponse.Body.String(), `"queued":true`) {
		t.Fatalf("series queue body = %s", seriesResponse.Body.String())
	}
}
