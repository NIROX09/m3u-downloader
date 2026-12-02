package store

import (
	"path/filepath"
	"testing"
)

func TestOpen_CreatesTables(t *testing.T) {
	db := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	row := s.DB().QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='jobs'")
	var n int
	if err := row.Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("jobs table count = %d, want 1", n)
	}
}

func TestOpen_IsIdempotent(t *testing.T) {
	db := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	s2.Close()
}

func TestOpen_WALEnabled(t *testing.T) {
	db := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var mode string
	if err := s.DB().QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want wal", mode)
	}
}

func TestDiscModePersistsAndRejectsInvalidValues(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	mode, err := s.GetDiscMode(t.Context())
	if err != nil || mode != "batch" {
		t.Fatalf("initial mode = %q, error = %v; want batch", mode, err)
	}
	if err := s.SetDiscMode(t.Context(), "quick"); err != nil {
		t.Fatal(err)
	}
	mode, err = s.GetDiscMode(t.Context())
	if err != nil || mode != "quick" {
		t.Fatalf("updated mode = %q, error = %v; want quick", mode, err)
	}
	if err := s.SetDiscMode(t.Context(), "unrestricted"); err == nil {
		t.Fatal("invalid disc mode should fail")
	}
	if err := s.SetDiscMode(t.Context(), "selective"); err != nil {
		t.Fatalf("selective disc mode: %v", err)
	}
	mode, err = s.GetDiscMode(t.Context())
	if err != nil || mode != "selective" {
		t.Fatalf("selective mode = %q, error = %v", mode, err)
	}
}

func TestDiscPreferenceMigrationPreservesExistingMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`DROP TABLE disc_preferences`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`
		CREATE TABLE disc_preferences (
			id INTEGER PRIMARY KEY CHECK(id=1),
			mode TEXT NOT NULL CHECK(mode IN ('batch','quick'))
		);
		INSERT INTO disc_preferences(id,mode) VALUES(1,'quick')`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mode, err := s.GetDiscMode(t.Context())
	if err != nil || mode != "quick" {
		t.Fatalf("migrated disc mode = %q, error = %v; want quick", mode, err)
	}
	if err := s.SetDiscMode(t.Context(), "selective"); err != nil {
		t.Fatalf("save mode after migration: %v", err)
	}
}

func TestDiscTitlePreviewSelectionLifecycle(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if err := s.SaveDiscTitlePreview(ctx, "disc-1", "E:", "TEST", "bluray",
		`[{"id":"0","size_bytes":10},{"id":"1","size_bytes":20}]`); err != nil {
		t.Fatal(err)
	}
	if err := s.SelectDiscTitles(ctx, "disc-1", []string{"1"}); err != nil {
		t.Fatal(err)
	}
	preview, err := s.GetDiscTitlePreview(ctx, "disc-1")
	if err != nil || preview.Status != "selected" || preview.SelectedJSON != `["1"]` {
		t.Fatalf("selected preview = %+v, error = %v", preview, err)
	}
	if err := s.SelectDiscTitles(ctx, "disc-1", []string{"missing"}); err == nil {
		t.Fatal("unknown title selection should fail")
	}
	claimed, err := s.ClaimDiscTitlePreview(ctx, "disc-1")
	if err != nil || !claimed {
		t.Fatalf("claim preview = %t, error = %v", claimed, err)
	}
	if err := s.SelectDiscTitles(ctx, "disc-1", []string{"0"}); err != ErrDiscTitlePreviewNotSelectable {
		t.Fatalf("select while reading error = %v", err)
	}
	if err := s.ResetDiscTitlePreview(ctx, "disc-1", "read failed"); err != nil {
		t.Fatal(err)
	}
	preview, err = s.GetDiscTitlePreview(ctx, "disc-1")
	if err != nil || preview.Status != "awaiting_selection" || preview.LastError != "read failed" {
		t.Fatalf("reset preview = %+v, error = %v", preview, err)
	}
}

func TestMetadataOnlyDiscPreviewCanBeSelected(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	if _, err := st.QueueDiscMetadataReread(ctx, "E:", "E:1234:TEST", "TEST"); err != nil {
		t.Fatal(err)
	}
	request, err := st.ClaimDiscReread(ctx, "E:")
	if err != nil || request == nil {
		t.Fatalf("claim metadata reread = %+v, error = %v", request, err)
	}
	if err := st.SaveDiscTitlePreviewWithMetadata(
		ctx, request.DiscKey, "E:", "TEST", "bluray",
		`[{"id":"0","size_bytes":10}]`,
		`{"title_t00.mkv":{"item_type":"episode","series_title":"Example","season_number":1,"episode_number":2}}`,
		"", true,
	); err != nil {
		t.Fatal(err)
	}
	preview, err := st.GetDiscTitlePreview(ctx, request.DiscKey)
	if err != nil || !preview.MetadataOnly ||
		preview.RecognitionJSON == "" || preview.Status != "awaiting_selection" {
		t.Fatalf("metadata-only preview = %+v, error = %v", preview, err)
	}
	if err := st.SelectDiscTitles(ctx, request.DiscKey, []string{"0"}); err != nil {
		t.Fatalf("select metadata-only preview: %v", err)
	}
	selected, err := st.GetSelectedManualDiscTitlePreview(ctx, "E:", "E:1234:TEST")
	if err != nil || selected.DiscKey != request.DiscKey || selected.Status != "selected" {
		t.Fatalf("selected manual preview = %+v, error = %v", selected, err)
	}
}

func TestDiscTitlePreviewListShowsOnlyLatestReadPerDrive(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	titles := `[{"id":"0","size_bytes":10}]`
	for _, key := range []string{"older-read", "latest-read"} {
		if err := st.SaveDiscTitlePreview(ctx, key, "E:", key, "bluray", titles); err != nil {
			t.Fatal(err)
		}
	}
	previews, err := st.ListDiscTitlePreviews(ctx)
	if err != nil || len(previews) != 1 || previews[0].DiscKey != "latest-read" {
		t.Fatalf("latest title preview = %+v, error = %v", previews, err)
	}
}

func TestCreateDiscJobRequiresStagedSourceAndListsMetadata(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	_, err = s.CreateDiscJob(t.Context(), NewDiscJob{
		DiscKey: "dvd-1", MediaType: "dvd", Mode: "batch",
		ItemType: "extra", SourcePath: "",
	})
	if err == nil {
		t.Fatal("job without staged source should fail")
	}

	id, err := s.CreateDiscJob(t.Context(), NewDiscJob{
		DiscKey: "dvd-1", MediaType: "dvd", Mode: "batch",
		ItemType: "extra", Title: "Behind the Scenes",
		SourcePath: filepath.Join(t.TempDir(), "extra.mkv"), TotalBytes: 1234,
	})
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := s.ListDiscJobs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ID != id || jobs[0].ItemType != "extra" ||
		jobs[0].Phase != "staged" || jobs[0].TotalBytes != 1234 {
		t.Fatalf("disc jobs = %+v", jobs)
	}
}
