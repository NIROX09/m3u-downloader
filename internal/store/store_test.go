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
