package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Thiritin/m3u-downloader/internal/mediathek"
	"github.com/Thiritin/m3u-downloader/internal/store"
)

func TestSearchMediathekResultsPaginatesLargeRequests(t *testing.T) {
	const totalResults = 250
	var offsets, sizes []int
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var query mediathek.SearchQuery
		if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
			t.Errorf("decode upstream query: %v", err)
			http.Error(w, "invalid query", http.StatusBadRequest)
			return
		}
		offsets = append(offsets, query.Offset)
		sizes = append(sizes, query.Size)
		count := query.Size
		if remaining := totalResults - query.Offset; count > remaining {
			count = remaining
		}
		results := make([]map[string]any, count)
		for i := range results {
			results[i] = map[string]any{
				"id":      fmt.Sprintf("item-%d", query.Offset+i),
				"channel": "ZDF",
				"topic":   "Testserie",
				"title":   fmt.Sprintf("Episode %d", query.Offset+i),
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": map[string]any{
				"results": results,
				"queryInfo": map[string]any{
					"totalResults": totalResults,
				},
			},
			"err": nil,
		})
	}))
	defer apiServer.Close()

	client, err := mediathek.NewClient(apiServer.URL, apiServer.Client())
	if err != nil {
		t.Fatal(err)
	}
	response, err := searchMediathekResults(context.Background(), client, mediathek.SearchQuery{
		Queries: []mediathek.QueryTerm{{Fields: []string{"topic"}, Query: "Testserie"}},
		Size:    totalResults,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Results) != totalResults || response.QueryInfo.TotalResults != totalResults {
		t.Fatalf("search result count = %d, total=%d; want %d", len(response.Results), response.QueryInfo.TotalResults, totalResults)
	}
	if len(offsets) != 2 || offsets[0] != 0 || offsets[1] != mediathekAPIMaxPageSize {
		t.Fatalf("upstream offsets = %v, want [0 %d]", offsets, mediathekAPIMaxPageSize)
	}
	if len(sizes) != 2 || sizes[0] != mediathekAPIMaxPageSize || sizes[1] != totalResults-mediathekAPIMaxPageSize {
		t.Fatalf("upstream page sizes = %v, want [%d %d]", sizes, mediathekAPIMaxPageSize, totalResults-mediathekAPIMaxPageSize)
	}
}

func TestValidateMediathekEpisodeIDs(t *testing.T) {
	items := []store.MediathekItemRow{
		{ID: 1, ContentType: "series_episode", Title: "Episode 1"},
		{ID: 2, ContentType: "unknown", Title: "Episode 2"},
		{ID: 3, ContentType: "movie", Title: "Film"},
		{ID: 4, ContentType: "series_episode", Title: "Episode 4 (Audiodeskription)"},
	}

	selected, err := validateMediathekEpisodeIDs([]int64{1, 2}, items)
	if err != nil {
		t.Fatalf("valid episode IDs rejected: %v", err)
	}
	if want := map[int64]struct{}{1: {}, 2: {}}; !reflect.DeepEqual(selected, want) {
		t.Fatalf("selected IDs = %v, want %v", selected, want)
	}

	for _, test := range []struct {
		name string
		ids  []int64
	}{
		{name: "non-positive", ids: []int64{0}},
		{name: "duplicate", ids: []int64{1, 1}},
		{name: "outside series", ids: []int64{5}},
		{name: "movie", ids: []int64{3}},
		{name: "audio description", ids: []int64{4}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := validateMediathekEpisodeIDs(test.ids, items); err == nil {
				t.Fatal("expected invalid item IDs to be rejected")
			}
		})
	}
}

func TestFirstMediathekWebsiteURLPrefersZDFVideoPage(t *testing.T) {
	items := []store.MediathekItemRow{
		{WebsiteURL: "https://www.zdf.de/serien/die-bergretter/staffeltrailer-neue-folgen-100.html"},
		{WebsiteURL: "https://www.zdf.de/video/serien/die-bergretter-104/episode-100"},
	}

	if got, want := firstMediathekWebsiteURL(items), items[1].WebsiteURL; got != want {
		t.Fatalf("selected website URL = %q, want %q", got, want)
	}
}

func TestBuildMediathekSeriesResponseGroupsSplitParts(t *testing.T) {
	items := []store.MediathekItemRow{
		{ID: 1, SeasonNumber: 14, EpisodeNumber: 2, EpisodeTitle: "Altes Eisen", PartNumber: 2},
		{ID: 2, SeasonNumber: 14, EpisodeNumber: 2, EpisodeTitle: "Altes Eisen", PartNumber: 1},
	}

	response := buildMediathekSeriesResponse("Thema", "ZDF", items)
	if len(response.Seasons) != 1 || len(response.Seasons[0].Episodes) != 1 {
		t.Fatalf("expected one season with one combined episode, got %+v", response.Seasons)
	}
	episode := response.Seasons[0].Episodes[0]
	if episode.Number != 2 || episode.Title != "Altes Eisen" || len(episode.Parts) != 2 {
		t.Fatalf("unexpected combined episode: %+v", episode)
	}
	if episode.Parts[0].PartNumber != 1 || episode.Parts[1].PartNumber != 2 {
		t.Fatalf("parts are not ordered: %+v", episode.Parts)
	}
}
