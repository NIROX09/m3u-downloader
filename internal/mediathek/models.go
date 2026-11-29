package mediathek

import (
	"encoding/json"
	"fmt"
)

type QueryTerm struct {
	Fields []string `json:"fields"`
	Query  string   `json:"query"`
}

type SearchQuery struct {
	Queries     []QueryTerm `json:"queries,omitempty"`
	Size        int         `json:"size,omitempty"`
	Offset      int         `json:"offset,omitempty"`
	DurationMin *int64      `json:"duration_min,omitempty"`
	DurationMax *int64      `json:"duration_max,omitempty"`
	Future      *bool       `json:"future,omitempty"`
	SortBy      string      `json:"sortBy,omitempty"`
	SortOrder   string      `json:"sortOrder,omitempty"`
}

func (q SearchQuery) Validate() error {
	if q.Size < 0 || q.Size > 1000 {
		return fmt.Errorf("MediathekViewWeb size must be between 0 and 1000")
	}
	if q.Offset < 0 {
		return fmt.Errorf("MediathekViewWeb offset cannot be negative")
	}
	if q.DurationMin != nil && *q.DurationMin < 0 {
		return fmt.Errorf("MediathekViewWeb duration_min cannot be negative")
	}
	if q.DurationMax != nil && *q.DurationMax < 0 {
		return fmt.Errorf("MediathekViewWeb duration_max cannot be negative")
	}
	for i, term := range q.Queries {
		if len(term.Fields) == 0 {
			return fmt.Errorf("MediathekViewWeb query %d has no fields", i)
		}
		if term.Query == "" {
			return fmt.Errorf("MediathekViewWeb query %d is empty", i)
		}
	}
	return nil
}

type SearchEntry struct {
	ID          string `json:"id"`
	Channel     string `json:"channel"`
	Topic       string `json:"topic"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Timestamp   int64  `json:"timestamp"`
	Duration    int64  `json:"duration"`
	Size        int64  `json:"size"`
	WebsiteURL  string `json:"url_website"`
	SubtitleURL string `json:"url_subtitle"`
	VideoURL    string `json:"url_video"`
	VideoLowURL string `json:"url_video_low"`
	VideoHDURL  string `json:"url_video_hd"`
}

type ContentType string

const (
	ContentTypeMovie         ContentType = "movie"
	ContentTypeSeriesEpisode ContentType = "series_episode"
	ContentTypeUnknown       ContentType = "unknown"
)

type Item struct {
	ExternalKey string          `json:"external_key"`
	ContentType ContentType     `json:"content_type"`
	Channel     string          `json:"channel"`
	Topic       string          `json:"topic"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Timestamp   int64           `json:"timestamp"`
	Duration    int64           `json:"duration"`
	Size        int64           `json:"size"`
	WebsiteURL  string          `json:"url_website"`
	SubtitleURL string          `json:"url_subtitle"`
	VideoURL    string          `json:"url_video"`
	VideoLowURL string          `json:"url_video_low"`
	VideoHDURL  string          `json:"url_video_hd"`
	RawMetadata json.RawMessage `json:"-"`
}

type QueryInfo struct {
	FilmlisteTimestamp int64  `json:"filmlisteTimestamp"`
	SearchEngineTime   string `json:"searchEngineTime"`
	ResultCount        int    `json:"resultCount"`
	TotalResults       int64  `json:"totalResults"`
	TotalRelation      string `json:"totalRelation"`
	TotalEntries       int64  `json:"totalEntries"`
}

type SearchResponse struct {
	Results   []Item    `json:"results"`
	QueryInfo QueryInfo `json:"queryInfo"`
}
