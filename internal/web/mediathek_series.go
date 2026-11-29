package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/mediathek"
	"github.com/Thiritin/m3u-downloader/internal/plex"
	"github.com/Thiritin/m3u-downloader/internal/store"
)

const mediathekSeriesPageSize = 1000

type mediathekSeriesResponse struct {
	Topic       string                    `json:"topic"`
	Channel     string                    `json:"channel"`
	Description string                    `json:"description"`
	Thumbnail   string                    `json:"thumbnail_url"`
	OverviewURL string                    `json:"overview_url"`
	OverviewErr string                    `json:"overview_error,omitempty"`
	Seasons     []mediathekSeasonResponse `json:"seasons"`
}

type mediathekSeasonResponse struct {
	Number   int                        `json:"season_number"`
	Episodes []mediathekEpisodeResponse `json:"episodes"`
}

type mediathekEpisodeResponse struct {
	Number      int                      `json:"episode_number"`
	Title       string                   `json:"title"`
	Description string                   `json:"description"`
	Parts       []store.MediathekItemRow `json:"parts"`
}

func (s *Server) handleMediathekSeries(w http.ResponseWriter, r *http.Request) {
	if s.mediathek == nil {
		http.Error(w, "MediathekViewWeb integration is disabled", http.StatusServiceUnavailable)
		return
	}
	topic := strings.TrimSpace(r.URL.Query().Get("topic"))
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	if topic == "" || channel == "" {
		http.Error(w, "topic and channel are required", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	items, err := s.refreshMediathekSeries(ctx, topic, channel)
	if err != nil {
		http.Error(w, fmt.Sprintf("load Mediathek series: %v", err), http.StatusBadGateway)
		return
	}
	if err := s.addMediathekJobStatuses(ctx, items); err != nil {
		http.Error(w, fmt.Sprintf("load Mediathek series job statuses: %v", err), http.StatusInternalServerError)
		return
	}
	response := buildMediathekSeriesResponse(topic, channel, items)
	if overviewURL := firstMediathekWebsiteURL(items); overviewURL != "" {
		overviewCtx, overviewCancel := context.WithTimeout(ctx, 10*time.Second)
		overview, overviewErr := mediathek.LoadSeriesOverview(overviewCtx, overviewURL, topic)
		overviewCancel()
		if overviewErr != nil {
			response.OverviewErr = overviewErr.Error()
			log.Printf("load Mediathek series overview for %q (%s): %v", topic, channel, overviewErr)
		} else {
			response.Description = overview.Description
			response.Thumbnail = overview.Thumbnail
			response.OverviewURL = overview.URL
		}
	}
	writeJSON(w, response)
}

func (s *Server) refreshMediathekSeries(
	ctx context.Context,
	topic, channel string,
) ([]store.MediathekItemRow, error) {
	offset := 0
	for {
		response, err := s.mediathek.Search(ctx, mediathek.SearchQuery{
			Queries: []mediathek.QueryTerm{
				{Fields: []string{"topic"}, Query: topic},
				{Fields: []string{"channel"}, Query: channel},
			},
			Size:   mediathekSeriesPageSize,
			Offset: offset,
		})
		if err != nil {
			return nil, fmt.Errorf("query MediathekViewWeb: %w", err)
		}
		rows := make([]store.MediathekItemRow, 0, len(response.Results))
		for _, result := range response.Results {
			if !strings.EqualFold(strings.TrimSpace(result.Topic), topic) ||
				!strings.EqualFold(strings.TrimSpace(result.Channel), channel) ||
				mediathek.IsAudioDescription(result.Title) {
				continue
			}
			rows = append(rows, store.MediathekItemRow{
				ExternalKey: result.ExternalKey,
				ContentType: string(result.ContentType),
				Channel:     result.Channel,
				Topic:       result.Topic,
				Title:       result.Title,
				Description: result.Description,
				Timestamp:   result.Timestamp,
				Duration:    result.Duration,
				Size:        result.Size,
				VideoHDURL:  result.VideoHDURL,
				VideoURL:    result.VideoURL,
				VideoLowURL: result.VideoLowURL,
				WebsiteURL:  result.WebsiteURL,
				SubtitleURL: result.SubtitleURL,
				RawMetadata: string(result.RawMetadata),
			})
		}
		if err := s.store.UpsertMediathekItems(ctx, rows); err != nil {
			return nil, fmt.Errorf("persist series results: %w", err)
		}
		if len(response.Results) == 0 {
			break
		}
		offset += len(response.Results)
		if response.QueryInfo.TotalResults <= int64(offset) {
			break
		}
		if offset >= 10000 {
			return nil, fmt.Errorf("series result set exceeds the 10000-item safety limit")
		}
	}

	items, err := s.store.ListMediathekSeriesItems(ctx, topic, channel)
	if err != nil {
		return nil, fmt.Errorf("read stored series results: %w", err)
	}
	filtered := make([]store.MediathekItemRow, 0, len(items))
	for _, item := range items {
		if mediathek.IsAudioDescription(item.Title) || item.ContentType == "movie" {
			continue
		}
		parsed := mediathek.ParseEpisodeTitle(item.Topic, item.Title)
		if item.ContentType == "unknown" {
			var season, episode *int
			if parsed.Numbered {
				season = &parsed.SeasonNumber
				episode = &parsed.EpisodeNumber
			}
			if err := s.store.SetMediathekMapping(
				ctx, item.ID, "series_episode", topic, season, episode,
			); err != nil {
				return nil, fmt.Errorf("classify series item %q: %w", item.ExternalKey, err)
			}
			item.ContentType = "series_episode"
			item.SeriesTitle = topic
			if parsed.Numbered {
				item.SeasonNumber = parsed.SeasonNumber
				item.EpisodeNumber = parsed.EpisodeNumber
			}
		}
		if item.ContentType != "series_episode" {
			continue
		}
		if parsed.Special {
			episodeNumber := item.EpisodeNumber
			if parsed.Numbered {
				episodeNumber = parsed.EpisodeNumber
			}
			var season, episode *int
			if episodeNumber > 0 {
				seasonNumber := 0
				season, episode = &seasonNumber, &episodeNumber
			}
			if item.SeasonNumber != 0 || item.EpisodeNumber != episodeNumber {
				if err := s.store.SetMediathekMapping(
					ctx, item.ID, "series_episode", topic, season, episode,
				); err != nil {
					return nil, fmt.Errorf("save Special mapping for %q: %w", item.ExternalKey, err)
				}
				item.SeasonNumber, item.EpisodeNumber = 0, episodeNumber
			}
		}
		if item.SeriesTitle == "" || (parsed.Numbered && item.EpisodeNumber == 0) {
			seriesTitle := item.SeriesTitle
			if seriesTitle == "" {
				seriesTitle = topic
			}
			seasonNumber, episodeNumber := item.SeasonNumber, item.EpisodeNumber
			var season, episode *int
			if episodeNumber > 0 {
				season, episode = &seasonNumber, &episodeNumber
			}
			if parsed.Numbered && item.EpisodeNumber == 0 {
				seasonNumber, episodeNumber = parsed.SeasonNumber, parsed.EpisodeNumber
				season, episode = &seasonNumber, &episodeNumber
			}
			if err := s.store.SetMediathekMapping(
				ctx, item.ID, "series_episode", seriesTitle, season, episode,
			); err != nil {
				return nil, fmt.Errorf("save series mapping for %q: %w", item.ExternalKey, err)
			}
			item.SeriesTitle = seriesTitle
			item.SeasonNumber, item.EpisodeNumber = seasonNumber, episodeNumber
		}
		item.EpisodeTitle = parsed.Title
		item.PartNumber = parsed.PartNumber
		item.Special = parsed.Special
		filtered = append(filtered, item)
	}
	return filtered, nil
}

func buildMediathekSeriesResponse(topic, channel string, items []store.MediathekItemRow) mediathekSeriesResponse {
	response := mediathekSeriesResponse{
		Topic: topic, Channel: channel, Seasons: []mediathekSeasonResponse{},
	}
	seasonMap := make(map[int]map[string]*mediathekEpisodeResponse)
	for _, item := range items {
		seasonNumber := item.SeasonNumber
		seasonEpisodes, ok := seasonMap[seasonNumber]
		if !ok {
			seasonEpisodes = make(map[string]*mediathekEpisodeResponse)
			seasonMap[seasonNumber] = seasonEpisodes
		}
		key := "item:" + strconv.FormatInt(item.ID, 10)
		if item.EpisodeNumber > 0 {
			key = fmt.Sprintf("episode:%d", item.EpisodeNumber)
		}
		episode, ok := seasonEpisodes[key]
		if !ok {
			episode = &mediathekEpisodeResponse{
				Number: item.EpisodeNumber, Title: item.EpisodeTitle,
				Description: item.Description, Parts: []store.MediathekItemRow{},
			}
			seasonEpisodes[key] = episode
		}
		if episode.Title == "" {
			episode.Title = item.EpisodeTitle
		}
		if episode.Description == "" {
			episode.Description = item.Description
		}
		episode.Parts = append(episode.Parts, item)
	}
	seasonNumbers := make([]int, 0, len(seasonMap))
	for seasonNumber := range seasonMap {
		seasonNumbers = append(seasonNumbers, seasonNumber)
	}
	sort.Ints(seasonNumbers)
	for _, seasonNumber := range seasonNumbers {
		season := mediathekSeasonResponse{
			Number: seasonNumber, Episodes: []mediathekEpisodeResponse{},
		}
		for _, episode := range seasonMap[seasonNumber] {
			sort.Slice(episode.Parts, func(i, j int) bool {
				if episode.Parts[i].PartNumber != episode.Parts[j].PartNumber {
					return episode.Parts[i].PartNumber < episode.Parts[j].PartNumber
				}
				return episode.Parts[i].Timestamp < episode.Parts[j].Timestamp
			})
			season.Episodes = append(season.Episodes, *episode)
		}
		sort.Slice(season.Episodes, func(i, j int) bool {
			if season.Episodes[i].Number == 0 || season.Episodes[j].Number == 0 {
				return season.Episodes[i].Title < season.Episodes[j].Title
			}
			return season.Episodes[i].Number < season.Episodes[j].Number
		})
		response.Seasons = append(response.Seasons, season)
	}
	return response
}

func firstMediathekWebsiteURL(items []store.MediathekItemRow) string {
	var fallback string
	for _, item := range items {
		raw := strings.TrimSpace(item.WebsiteURL)
		if raw == "" {
			continue
		}
		if fallback == "" {
			fallback = raw
		}
		parsed, err := url.Parse(raw)
		if err == nil {
			host := strings.ToLower(parsed.Hostname())
			if (host == "zdf.de" || strings.HasSuffix(host, ".zdf.de")) &&
				strings.HasPrefix(parsed.Path, "/video/serien/") {
				return raw
			}
		}
	}
	return fallback
}

func validateMediathekEpisodeIDs(
	itemIDs []int64,
	items []store.MediathekItemRow,
) (map[int64]struct{}, error) {
	selected := make(map[int64]struct{}, len(itemIDs))
	for _, id := range itemIDs {
		if id < 1 {
			return nil, fmt.Errorf("episode item_ids must be positive")
		}
		if _, duplicate := selected[id]; duplicate {
			return nil, fmt.Errorf("episode item_ids must not contain duplicates")
		}
		selected[id] = struct{}{}
	}

	available := make(map[int64]struct{}, len(items))
	for _, item := range items {
		if item.ContentType != "movie" && !mediathek.IsAudioDescription(item.Title) {
			available[item.ID] = struct{}{}
		}
	}
	for id := range selected {
		if _, ok := available[id]; !ok {
			return nil, fmt.Errorf("episode item_ids must belong to the requested series")
		}
	}
	return selected, nil
}

func mediathekDestinationExists(path string) (bool, error) {
	candidates := []string{path}
	if legacyPath, ok := plex.LegacyEpisodePartPath(path); ok {
		candidates = append(candidates, legacyPath)
	}
	for _, candidate := range candidates {
		if _, err := os.Lstat(candidate); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("check existing Mediathek destination %q: %w", candidate, err)
		}
	}
	return false, nil
}

func (s *Server) handleQueueMediathekSeries(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input struct {
		Topic        string  `json:"topic"`
		Channel      string  `json:"channel"`
		Scope        string  `json:"scope"`
		SeasonNumber *int    `json:"season_number"`
		ItemIDs      []int64 `json:"item_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	input.Topic = strings.TrimSpace(input.Topic)
	input.Channel = strings.TrimSpace(input.Channel)
	if input.Topic == "" || input.Channel == "" {
		http.Error(w, "topic and channel are required", http.StatusBadRequest)
		return
	}
	if input.Scope != "series" && input.Scope != "season" && input.Scope != "episode" {
		http.Error(w, "scope must be series, season, or episode", http.StatusBadRequest)
		return
	}
	if input.Scope == "season" && (input.SeasonNumber == nil || *input.SeasonNumber < 0) {
		http.Error(w, "a non-negative season_number is required", http.StatusBadRequest)
		return
	}
	if input.Scope == "episode" && len(input.ItemIDs) == 0 {
		http.Error(w, "episode item_ids are required", http.StatusBadRequest)
		return
	}
	if s.enqueueCfg.SeriesDir == "" {
		http.Error(w, "series library path is not configured", http.StatusConflict)
		return
	}

	items, err := s.store.ListMediathekSeriesItems(r.Context(), input.Topic, input.Channel)
	if err != nil {
		http.Error(w, fmt.Sprintf("load Mediathek series items: %v", err), http.StatusInternalServerError)
		return
	}
	selected := make(map[int64]struct{})
	if input.Scope == "episode" {
		selected, err = validateMediathekEpisodeIDs(input.ItemIDs, items)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	statuses, err := s.store.JobStatusByMediaSource(r.Context(), store.SourceMediathek)
	if err != nil {
		http.Error(w, fmt.Sprintf("load Mediathek job statuses: %v", err), http.StatusInternalServerError)
		return
	}
	queued, confirmation, alreadyQueued, skipped := 0, 0, 0, 0
	for _, item := range items {
		if item.ContentType == "movie" || mediathek.IsAudioDescription(item.Title) {
			continue
		}
		parsed := mediathek.ParseEpisodeTitle(item.Topic, item.Title)
		if item.ContentType == "unknown" {
			var season, episode *int
			if parsed.Numbered {
				season = &parsed.SeasonNumber
				episode = &parsed.EpisodeNumber
			}
			if err := s.store.SetMediathekMapping(
				r.Context(), item.ID, "series_episode", input.Topic, season, episode,
			); err != nil {
				http.Error(w, fmt.Sprintf("classify Mediathek item %q: %v", item.ExternalKey, err), http.StatusInternalServerError)
				return
			}
			item.ContentType = "series_episode"
			item.SeriesTitle = input.Topic
			if parsed.Numbered {
				item.SeasonNumber = parsed.SeasonNumber
				item.EpisodeNumber = parsed.EpisodeNumber
			}
		}
		if item.ContentType != "series_episode" {
			continue
		}
		if parsed.Special {
			episodeNumber := item.EpisodeNumber
			if parsed.Numbered {
				episodeNumber = parsed.EpisodeNumber
			}
			var season, episode *int
			if episodeNumber > 0 {
				seasonNumber := 0
				season, episode = &seasonNumber, &episodeNumber
			}
			if item.SeasonNumber != 0 || item.EpisodeNumber != episodeNumber {
				if err := s.store.SetMediathekMapping(
					r.Context(), item.ID, "series_episode", input.Topic, season, episode,
				); err != nil {
					http.Error(w, fmt.Sprintf("save Special mapping for %q: %v", item.ExternalKey, err), http.StatusInternalServerError)
					return
				}
				item.SeasonNumber, item.EpisodeNumber = 0, episodeNumber
			}
		}
		switch input.Scope {
		case "season":
			if item.SeasonNumber != *input.SeasonNumber {
				continue
			}
		case "episode":
			if _, ok := selected[item.ID]; !ok {
				continue
			}
		}

		if item.SeriesTitle == "" || (parsed.Numbered && item.EpisodeNumber == 0) {
			seriesTitle := item.SeriesTitle
			if seriesTitle == "" {
				seriesTitle = input.Topic
			}
			seasonNumber, episodeNumber := item.SeasonNumber, item.EpisodeNumber
			var season, episode *int
			if episodeNumber > 0 {
				season, episode = &seasonNumber, &episodeNumber
			}
			if parsed.Numbered && item.EpisodeNumber == 0 {
				seasonNumber, episodeNumber = parsed.SeasonNumber, parsed.EpisodeNumber
				season, episode = &seasonNumber, &episodeNumber
			}
			if err := s.store.SetMediathekMapping(
				r.Context(), item.ID, "series_episode", seriesTitle, season, episode,
			); err != nil {
				http.Error(w, fmt.Sprintf("save series mapping for %q: %v", item.ExternalKey, err), http.StatusInternalServerError)
				return
			}
			item.SeriesTitle = seriesTitle
			item.SeasonNumber, item.EpisodeNumber = seasonNumber, episodeNumber
		}
		episodeTitle := parsed.Title
		if episodeTitle == "" {
			episodeTitle = item.Title
		}
		var destination string
		if parsed.Numbered {
			destination = plex.EpisodePartPath(
				s.enqueueCfg.SeriesDir, input.Topic, parsed.SeasonNumber, parsed.EpisodeNumber, parsed.PartNumber,
			)
		} else if item.EpisodeNumber > 0 {
			destination = plex.EpisodePartPath(
				s.enqueueCfg.SeriesDir, input.Topic, item.SeasonNumber, item.EpisodeNumber, parsed.PartNumber,
			)
		} else {
			destination, err = plex.MediathekUnnumberedEpisodePath(
				s.enqueueCfg.SeriesDir, input.Topic, episodeTitle, item.Timestamp,
			)
			if err != nil {
				http.Error(w, fmt.Sprintf("build destination for %q: %v", item.ExternalKey, err), http.StatusBadRequest)
				return
			}
		}
		destinationExists, err := mediathekDestinationExists(destination)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var enqueueErr error
		if statuses[store.JobStatusKey("episode", int(item.ID))] == "completed" || destinationExists {
			_, enqueueErr = s.store.RequestMediathekRedownload(r.Context(), item.ID, destination)
			if enqueueErr == nil {
				confirmation++
			}
		} else {
			_, enqueueErr = s.store.EnqueueMediathekItem(r.Context(), item.ID, destination)
		}
		if enqueueErr != nil {
			switch {
			case errors.Is(enqueueErr, store.ErrAlreadyQueued):
				alreadyQueued++
			case errors.Is(enqueueErr, store.ErrInvalidContentType), errors.Is(enqueueErr, store.ErrInvalidMediathekMapping):
				http.Error(w, enqueueErr.Error(), http.StatusConflict)
				return
			default:
				http.Error(w, fmt.Sprintf("enqueue Mediathek item %q: %v", item.ExternalKey, enqueueErr), http.StatusInternalServerError)
				return
			}
		} else {
			queued++
		}
	}
	if queued+alreadyQueued == 0 {
		skipped = len(items)
	}
	writeJSON(w, map[string]int{
		"queued_count": queued, "confirmation_count": confirmation,
		"already_queued_count": alreadyQueued, "skipped_count": skipped,
	})
}

func (s *Server) handleRemoveMediathekSeriesQueue(w http.ResponseWriter, r *http.Request) {
	title := strings.TrimSpace(r.URL.Query().Get("series_title"))
	if title == "" {
		http.Error(w, "series_title is required", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	removed, err := s.store.RemoveMediathekEpisodeJobs(ctx, title, nil)
	if err != nil {
		http.Error(w, fmt.Sprintf("remove Mediathek series from queue: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "removed", "removed_count": removed})
}

func (s *Server) handleRemoveMediathekSeasonQueue(w http.ResponseWriter, r *http.Request) {
	title := strings.TrimSpace(r.URL.Query().Get("series_title"))
	seasonNumber, err := strconv.Atoi(r.URL.Query().Get("season"))
	if title == "" || err != nil || seasonNumber < 0 {
		http.Error(w, "series_title and a non-negative season are required", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	removed, err := s.store.RemoveMediathekEpisodeJobs(ctx, title, &seasonNumber)
	if err != nil {
		http.Error(w, fmt.Sprintf("remove Mediathek season from queue: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "removed", "removed_count": removed})
}
