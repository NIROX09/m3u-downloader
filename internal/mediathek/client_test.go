package mediathek

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestClientSearchUsesVerifiedRequestAndMapsResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/api/query" {
			t.Errorf("path = %q, want /api/query", r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", got)
		}
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("Accept = %q, want application/json", got)
		}

		var query map[string]any
		if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
			t.Errorf("decode request body: %v", err)
			return
		}
		if got, want := query["size"], float64(25); got != want {
			t.Errorf("size = %v, want %v", got, want)
		}
		terms, ok := query["queries"].([]any)
		if !ok || len(terms) != 1 {
			t.Fatalf("queries = %#v, want one query term", query["queries"])
		}
		term := terms[0].(map[string]any)
		if got, want := term["query"], "Tatort"; got != want {
			t.Errorf("query text = %v, want %q", got, want)
		}
		fields := term["fields"].([]any)
		if !reflect.DeepEqual(fields, []any{"topic", "title"}) {
			t.Errorf("query fields = %#v", fields)
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"result": {
				"results": [{
					"id": "item-1",
					"channel": "ARD",
					"topic": "Krimi",
					"title": "Tatort",
					"description": "Beschreibung",
					"timestamp": 1730000000,
					"duration": 5400,
					"size": 123456,
					"url_website": "https://example.test/film",
					"url_subtitle": "https://example.test/subtitle",
					"url_video": "https://example.test/video.mp4",
					"url_video_low": "https://example.test/low.mp4",
					"url_video_hd": "https://example.test/hd.mp4"
				}],
				"queryInfo": {
					"filmlisteTimestamp": 1729999999,
					"searchEngineTime": "2.50",
					"resultCount": 1,
					"totalResults": 1,
					"totalRelation": "eq",
					"totalEntries": 100
				}
			},
			"err": null
		}`))
	}))
	defer server.Close()

	client, err := NewClient(server.URL+"/api/query", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Search(context.Background(), SearchQuery{
		Queries: []QueryTerm{{Fields: []string{"topic", "title"}, Query: "Tatort"}},
		Size:    25,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Results) != 1 {
		t.Fatalf("results = %d, want 1", len(response.Results))
	}
	item := response.Results[0]
	if item.ExternalKey != "item-1" || item.ContentType != ContentTypeUnknown {
		t.Fatalf("mapped identity/type = %q/%q", item.ExternalKey, item.ContentType)
	}
	if got := item.PreferredVideoURL(); got != "https://example.test/hd.mp4" {
		t.Errorf("preferred URL = %q", got)
	}
	if response.QueryInfo.TotalResults != 1 || response.QueryInfo.TotalRelation != "eq" {
		t.Errorf("query info = %+v", response.QueryInfo)
	}
}

func TestClientSearchReturnsAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"result":null,"err":["cannot query while indexing"]}`))
	}))
	defer server.Close()
	client, err := NewClient(server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.Search(context.Background(), SearchQuery{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d", apiErr.StatusCode)
	}
	if got := apiErr.Error(); got != "MediathekViewWeb API returned HTTP 503: cannot query while indexing" {
		t.Errorf("error message = %q", got)
	}
}

func TestSearchQueryValidation(t *testing.T) {
	negativeOffset := SearchQuery{Offset: -1}
	if err := negativeOffset.Validate(); err == nil {
		t.Fatal("negative offset was accepted")
	}
	oversized := SearchQuery{Size: 1001}
	if err := oversized.Validate(); err == nil {
		t.Fatal("size greater than API maximum was accepted")
	}
	missingFields := SearchQuery{Queries: []QueryTerm{{Query: "film"}}}
	if err := missingFields.Validate(); err == nil {
		t.Fatal("query term without fields was accepted")
	}
}

func TestNewClientRejectsUnsupportedEndpoint(t *testing.T) {
	for _, endpoint := range []string{"file:///tmp/api", "https:///api", "://bad"} {
		if _, err := NewClient(endpoint, nil); err == nil {
			t.Errorf("NewClient(%q) succeeded", endpoint)
		}
	}
}
