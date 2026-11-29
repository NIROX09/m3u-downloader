package mediathek

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/plex"
	"github.com/Thiritin/m3u-downloader/internal/store"
)

type Synchronizer struct {
	Client    *Client
	Store     *store.Store
	SeriesDir string
	Logger    *slog.Logger
}

func (s *Synchronizer) log() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func (s *Synchronizer) Run(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		return errors.New("Mediathek subscription sync interval must be positive")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := s.SyncOnce(ctx); err != nil && ctx.Err() == nil {
			s.log().Error("Mediathek subscription sync failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Synchronizer) SyncOnce(ctx context.Context) error {
	if s.Client == nil || s.Store == nil {
		return errors.New("Mediathek subscription sync requires a client and store")
	}
	if strings.TrimSpace(s.SeriesDir) == "" {
		return errors.New("Mediathek subscription sync requires a series destination")
	}
	subscriptions, err := s.Store.ListMediathekSubscriptions(ctx)
	if err != nil {
		return fmt.Errorf("list Mediathek subscriptions: %w", err)
	}
	statuses, err := s.Store.JobStatusByMediaSource(ctx, store.SourceMediathek)
	if err != nil {
		return fmt.Errorf("load Mediathek job statuses: %w", err)
	}
	for _, subscription := range subscriptions {
		if !subscription.Active {
			continue
		}
		if err := s.syncSubscription(ctx, subscription, statuses); err != nil {
			return fmt.Errorf("sync Mediathek subscription %d (%s): %w",
				subscription.ID, subscription.Title, err)
		}
	}
	return nil
}

func (s *Synchronizer) syncSubscription(
	ctx context.Context,
	subscription store.MediathekSubscriptionRow,
	statuses map[string]string,
) error {
	var filter store.MediathekSubscriptionFilter
	if err := json.Unmarshal([]byte(subscription.SearchJSON), &filter); err != nil {
		return fmt.Errorf("decode search filter: %w", err)
	}
	offset := 0
	for {
		response, err := s.Client.Search(ctx, SearchQuery{
			Queries: []QueryTerm{
				{Fields: []string{"topic"}, Query: filter.Topic},
				{Fields: []string{"channel"}, Query: filter.Channel},
			},
			Size:   1000,
			Offset: offset,
		})
		if err != nil {
			return fmt.Errorf("query MediathekViewWeb: %w", err)
		}
		for _, result := range response.Results {
			if !strings.EqualFold(strings.TrimSpace(result.Channel), filter.Channel) ||
				!strings.EqualFold(strings.TrimSpace(result.Topic), filter.Topic) {
				continue
			}
			if IsAudioDescription(result.Title) {
				continue
			}
			if strings.TrimSpace(result.ExternalKey) == "" || strings.TrimSpace(result.Title) == "" {
				continue
			}
			if result.Timestamp <= subscription.CreatedAt {
				continue
			}
			if err := s.Store.UpsertMediathekItems(ctx, []store.MediathekItemRow{{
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
			}}); err != nil {
				return fmt.Errorf("store result %q: %w", result.ExternalKey, err)
			}
			item, err := s.Store.GetMediathekItemByExternalKey(ctx, result.ExternalKey)
			if err != nil {
				return fmt.Errorf("load result %q: %w", result.ExternalKey, err)
			}
			if item == nil {
				return fmt.Errorf("stored result %q was not found", result.ExternalKey)
			}
			if item.ContentType == "unknown" {
				parsed := ParseEpisodeTitle(item.Topic, item.Title)
				var season, episode *int
				if parsed.Numbered {
					season = &parsed.SeasonNumber
					episode = &parsed.EpisodeNumber
				}
				if err := s.Store.SetMediathekMapping(
					ctx, item.ID, "series_episode", filter.SeriesTitle, season, episode,
				); err != nil {
					return fmt.Errorf("classify result %q as subscribed series episode: %w", result.ExternalKey, err)
				}
				item.ContentType = "series_episode"
				item.SeriesTitle = filter.SeriesTitle
				if parsed.Numbered {
					item.SeasonNumber = parsed.SeasonNumber
					item.EpisodeNumber = parsed.EpisodeNumber
				}
			}
			if item.ContentType != "series_episode" ||
				!strings.EqualFold(strings.TrimSpace(item.SeriesTitle), filter.SeriesTitle) {
				continue
			}
			parsed := ParseEpisodeTitle(item.Topic, item.Title)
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
					if err := s.Store.SetMediathekMapping(
						ctx, item.ID, "series_episode", filter.SeriesTitle, season, episode,
					); err != nil {
						return fmt.Errorf("save Special mapping for %q: %w", item.ExternalKey, err)
					}
					item.SeasonNumber, item.EpisodeNumber = 0, episodeNumber
				}
			}
			kind := "episode"
			key := store.JobStatusKey(kind, int(item.ID))
			if statuses[key] != "" {
				continue
			}
			var destPath string
			if parsed.Numbered {
				destPath = plex.EpisodePartPath(
					s.SeriesDir, item.SeriesTitle, parsed.SeasonNumber, parsed.EpisodeNumber, parsed.PartNumber,
				)
			} else if item.EpisodeNumber > 0 {
				destPath = plex.EpisodePartPath(
					s.SeriesDir, item.SeriesTitle, item.SeasonNumber, item.EpisodeNumber, parsed.PartNumber,
				)
			} else {
				destPath, err = plex.MediathekUnnumberedEpisodePath(
					s.SeriesDir, item.SeriesTitle, parsed.Title, item.Timestamp,
				)
			}
			if err != nil {
				return fmt.Errorf("build destination for result %q: %w", result.ExternalKey, err)
			}
			if _, err := s.Store.EnqueueMediathekItem(ctx, item.ID, destPath); err != nil {
				if errors.Is(err, store.ErrAlreadyQueued) {
					statuses[key] = "pending"
					continue
				}
				return fmt.Errorf("enqueue result %q: %w", result.ExternalKey, err)
			}
			statuses[key] = "pending"
		}
		if len(response.Results) == 0 ||
			response.QueryInfo.TotalResults <= int64(offset+len(response.Results)) {
			break
		}
		offset += len(response.Results)
	}
	if err := s.Store.MarkMediathekSubscriptionSynced(ctx, subscription.ID); err != nil {
		return fmt.Errorf("update last sync time: %w", err)
	}
	return nil
}
