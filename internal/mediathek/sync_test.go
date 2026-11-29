package mediathek

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/plex"
	"github.com/Thiritin/m3u-downloader/internal/store"
)

func TestSynchronizerQueuesExactSubscribedEpisodesOnce(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.CreateMediathekSubscription(context.Background(), store.MediathekSubscriptionFilter{
		SeriesTitle: "Meine Sendung",
		Channel:     "ARD",
		Topic:       "Meine Sendung",
	}); err != nil {
		t.Fatal(err)
	}
	airedAt := time.Now().Add(time.Hour).Unix()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request = %s, Content-Type=%q", r.Method, r.Header.Get("Content-Type"))
		}
		var query SearchQuery
		if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
			t.Errorf("decode search request: %v", err)
		}
		if query.Size != 1000 || query.Offset != 0 || len(query.Queries) != 2 {
			t.Errorf("subscription search query = %+v", query)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fmt.Sprintf(`{
			"result":{"results":[
				{"id":"episode-1","channel":"ARD","topic":"Meine Sendung","title":"Neue Folge",
				 "timestamp":%d,"duration":1800,"url_video":"https://example.test/one.mp4"},
				{"id":"other-show","channel":"ARD","topic":"Andere Sendung","title":"Nicht zuordnen",
				 "timestamp":1730000001,"url_video":"https://example.test/other.mp4"},
				{"id":"other-channel","channel":"ZDF","topic":"Meine Sendung","title":"Nicht zuordnen",
				 "timestamp":1730000002,"url_video":"https://example.test/channel.mp4"},
				{"id":"old-episode","channel":"ARD","topic":"Meine Sendung","title":"Alte Folge",
				 "timestamp":1730000003,"url_video":"https://example.test/old.mp4"}
			],"queryInfo":{"totalResults":4}},
			"err":null
		}`, airedAt)))
	}))
	defer api.Close()
	client, err := NewClient(api.URL, api.Client())
	if err != nil {
		t.Fatal(err)
	}
	syncer := &Synchronizer{Client: client, Store: st, SeriesDir: filepath.Join(t.TempDir(), "Series")}

	for run := 0; run < 2; run++ {
		if err := syncer.SyncOnce(context.Background()); err != nil {
			t.Fatalf("sync run %d: %v", run+1, err)
		}
	}

	jobs, err := st.ListJobs(context.Background(), "pending")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("pending jobs = %+v, want one exact matching episode", jobs)
	}
	expectedPath, err := plex.MediathekUnnumberedEpisodePath(syncer.SeriesDir, "Meine Sendung", "Neue Folge", airedAt)
	if err != nil {
		t.Fatal(err)
	}
	if jobs[0].Source != store.SourceMediathek ||
		jobs[0].ContentType != "series_episode" || jobs[0].DestPath != expectedPath {
		t.Fatalf("queued subscription job = %+v", jobs[0])
	}
	item, err := st.GetMediathekItemByExternalKey(context.Background(), "episode-1")
	if err != nil {
		t.Fatal(err)
	}
	if item == nil || item.ContentType != "series_episode" ||
		item.SeriesTitle != "Meine Sendung" || item.SeasonNumber != 0 || item.EpisodeNumber != 0 {
		t.Fatalf("automatically mapped item = %+v", item)
	}
	if other, err := st.GetMediathekItemByExternalKey(context.Background(), "other-show"); err != nil || other != nil {
		t.Fatalf("unmatched topic was stored: item=%+v err=%v", other, err)
	}
	if old, err := st.GetMediathekItemByExternalKey(context.Background(), "old-episode"); err != nil || old != nil {
		t.Fatalf("episode aired before subscription was stored: item=%+v err=%v", old, err)
	}
}
