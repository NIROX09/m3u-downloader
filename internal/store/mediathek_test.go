package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestMediathekItemsUpsertAndPreserveManualClassification(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	item := MediathekItemRow{
		ExternalKey: "mvw-1",
		ContentType: "unknown",
		Channel:     "ARD",
		Topic:       "Krimi",
		Title:       "Tatort",
		Timestamp:   1730000000,
		Duration:    5400,
		VideoHDURL:  "https://example.test/hd.mp4",
		RawMetadata: `{"id":"mvw-1"}`,
	}
	if err := s.UpsertMediathekItems(ctx, []MediathekItemRow{item}); err != nil {
		t.Fatal(err)
	}
	items, total, err := s.ListMediathekItems(ctx, "TATORT", "", 25, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("search result count/list = %d/%d", total, len(items))
	}
	if items[0].ExternalKey != item.ExternalKey || items[0].ContentType != "unknown" {
		t.Fatalf("stored item identity/type = %q/%q", items[0].ExternalKey, items[0].ContentType)
	}
	if err := s.SetMediathekContentType(ctx, items[0].ID, "movie"); err != nil {
		t.Fatal(err)
	}

	item.Title = "Tatort - aktualisiert"
	item.LastSeenAt = 1730000100
	if err := s.UpsertMediathekItems(ctx, []MediathekItemRow{item}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetMediathekItem(ctx, items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ContentType != "movie" || stored.Title != item.Title {
		t.Fatalf("upsert lost user classification or latest metadata: %+v", stored)
	}
}

func TestListMediathekSeriesItemsMatchesTopicAndChannel(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	items := []MediathekItemRow{
		{ExternalKey: "zdf-1", ContentType: "unknown", Channel: "ZDF", Topic: "Show", Title: "S01/E01"},
		{ExternalKey: "zdf-2", ContentType: "unknown", Channel: "ZDF", Topic: "Show", Title: "S01/E02"},
		{ExternalKey: "ard-1", ContentType: "unknown", Channel: "ARD", Topic: "Show", Title: "S01/E01"},
		{ExternalKey: "zdf-other", ContentType: "unknown", Channel: "ZDF", Topic: "Other", Title: "S01/E01"},
	}
	if err := s.UpsertMediathekItems(ctx, items); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListMediathekSeriesItems(ctx, "show", "zdf")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ExternalKey != "zdf-1" || got[1].ExternalKey != "zdf-2" {
		t.Fatalf("series rows = %+v, want the two ZDF episodes", got)
	}
}

func TestMediathekUnknownCannotBeQueuedUntilClassified(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.UpsertMediathekItems(ctx, []MediathekItemRow{{
		ExternalKey: "mvw-unknown", ContentType: "unknown", Title: "Unklarer Beitrag",
	}}); err != nil {
		t.Fatal(err)
	}
	items, _, err := s.ListMediathekItems(ctx, "", "unknown", 10, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("list unknown items = %d, err=%v", len(items), err)
	}
	if _, err := s.EnqueueMediathekItem(ctx, items[0].ID, "/movies/unknown.mkv"); !errors.Is(err, ErrInvalidContentType) {
		t.Fatalf("enqueue unknown type error = %v, want ErrInvalidContentType", err)
	}
	if err := s.SetMediathekContentType(ctx, items[0].ID, "movie"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnqueueMediathekItem(ctx, items[0].ID, "/movies/movie.mkv"); err != nil {
		t.Fatal(err)
	}
}

func TestMediathekRedownloadRequiresConfirmation(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.UpsertMediathekItems(ctx, []MediathekItemRow{
		{ExternalKey: "mvw-redownload", ContentType: "movie", Title: "Film"},
		{ExternalKey: "mvw-existing-file", ContentType: "movie", Title: "Other Film"},
	}); err != nil {
		t.Fatal(err)
	}
	item, err := s.GetMediathekItemByExternalKey(ctx, "mvw-redownload")
	if err != nil || item == nil {
		t.Fatalf("load item = %+v, err=%v", item, err)
	}
	otherItem, err := s.GetMediathekItemByExternalKey(ctx, "mvw-existing-file")
	if err != nil || otherItem == nil {
		t.Fatalf("load other item = %+v, err=%v", otherItem, err)
	}
	originalID, err := s.EnqueueMediathekItem(ctx, item.ID, "/movies/film.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteJob(ctx, originalID); err != nil {
		t.Fatal(err)
	}
	requestID, err := s.RequestMediathekRedownload(ctx, item.ID, "/movies/film.mkv")
	if err != nil {
		t.Fatal(err)
	}
	untrackedRequestID, err := s.RequestMediathekRedownload(ctx, otherItem.ID, "/movies/other.mkv")
	if err != nil {
		t.Fatalf("request for existing file without completed history: %v", err)
	}
	requested, err := s.ListJobs(ctx, "pending")
	if err != nil || len(requested) != 2 {
		t.Fatalf("pending confirmation jobs = %d, err=%v", len(requested), err)
	}
	for _, job := range requested {
		if (job.ID != requestID && job.ID != untrackedRequestID) ||
			job.Phase != "awaiting_confirmation" || job.OverwriteAllowed {
			t.Fatalf("unconfirmed re-download job = %+v", job)
		}
	}
	claimed, err := s.ClaimNextForSource(ctx, SourceMediathek)
	if err != nil || claimed != nil {
		t.Fatalf("claim before confirmation = %+v, err=%v", claimed, err)
	}
	if err := s.ConfirmMediathekRedownload(ctx, requestID); err != nil {
		t.Fatal(err)
	}
	claimed, err = s.ClaimNextForSource(ctx, SourceMediathek)
	if err != nil || claimed == nil || !claimed.OverwriteAllowed {
		t.Fatalf("confirmed re-download job = %+v, err=%v", claimed, err)
	}
	if err := s.ConfirmMediathekRedownload(ctx, requestID); !errors.Is(err, ErrJobNotAwaitingConfirmation) {
		t.Fatalf("duplicate confirmation error = %v, want ErrJobNotAwaitingConfirmation", err)
	}
}

func TestUpsertMediathekItemsRejectsUnsupportedType(t *testing.T) {
	s := newTestStore(t)
	err := s.UpsertMediathekItems(context.Background(), []MediathekItemRow{{
		ExternalKey: "mvw-invalid", ContentType: "series", Title: "Ungültiger Typ",
	}})
	if !errors.Is(err, ErrInvalidContentType) {
		t.Fatalf("error = %v, want ErrInvalidContentType", err)
	}
}

func TestMediathekSubscriptionLifecycle(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	filter := MediathekSubscriptionFilter{
		SeriesTitle: "Meine Sendung",
		Channel:     "ARD",
		Topic:       "Sendungstitel",
	}
	id, err := s.CreateMediathekSubscription(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateMediathekSubscription(ctx, filter); !errors.Is(err, ErrMediathekSubscriptionExists) {
		t.Fatalf("duplicate subscription error = %v", err)
	}
	subscriptions, err := s.ListMediathekSubscriptions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(subscriptions) != 1 || subscriptions[0].ID != id ||
		subscriptions[0].Title != filter.SeriesTitle ||
		subscriptions[0].Channel != filter.Channel ||
		subscriptions[0].Topic != filter.Topic || !subscriptions[0].Active {
		t.Fatalf("subscriptions = %+v", subscriptions)
	}
	if err := s.MarkMediathekSubscriptionSynced(ctx, id); err != nil {
		t.Fatal(err)
	}
	subscriptions, err = s.ListMediathekSubscriptions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(subscriptions) != 1 || subscriptions[0].LastSyncedAt == nil {
		t.Fatalf("subscription last sync = %+v", subscriptions)
	}
	if err := s.DeleteMediathekSubscription(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteMediathekSubscription(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("delete missing subscription error = %v", err)
	}
}
