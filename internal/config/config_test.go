package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoad_ValidConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	body := `
[provider]
base_url = "http://example.com"
username = "u"
password = "p"
user_agent = "LimePlayer"

[output]
movies_dir = "/tmp/movies"
series_dir = "/tmp/tv"

[downloader]
remux = true
max_retries = 3
backoff_seconds = [5, 30, 120]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Provider.BaseURL != "http://example.com" {
		t.Errorf("base_url = %q", c.Provider.BaseURL)
	}
	if c.Provider.UserAgent != "LimePlayer" {
		t.Errorf("user_agent = %q", c.Provider.UserAgent)
	}
	if !c.Downloader.Remux {
		t.Error("remux should be true")
	}
	if got := c.Downloader.BackoffSeconds; len(got) != 3 || got[2] != 120 {
		t.Errorf("backoff_seconds = %v", got)
	}
}

func TestValidate_MissingBaseURL(t *testing.T) {
	c := &Config{}
	c.Output.MoviesDir = "/m"
	c.Output.SeriesDir = "/s"
	c.Provider.Username = "u"
	c.Provider.Password = "p"
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for missing base_url")
	}
}

func TestValidate_WebListenDefault(t *testing.T) {
	c := &Config{}
	c.Provider.BaseURL = "http://x"
	c.Provider.Username = "u"
	c.Provider.Password = "p"
	c.Output.MoviesDir = "/m"
	c.Output.SeriesDir = "/s"
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if c.Web.ListenAddr != "0.0.0.0:8765" {
		t.Errorf("Web.ListenAddr = %q", c.Web.ListenAddr)
	}
}

func TestValidate_DefaultsApplied(t *testing.T) {
	c := &Config{}
	c.Provider.BaseURL = "http://x"
	c.Provider.Username = "u"
	c.Provider.Password = "p"
	c.Output.MoviesDir = "/m"
	c.Output.SeriesDir = "/s"
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if c.Provider.UserAgent != "LimePlayer" {
		t.Errorf("default user_agent: %q", c.Provider.UserAgent)
	}
	if c.Downloader.MaxRetries != 3 {
		t.Errorf("default max_retries: %d", c.Downloader.MaxRetries)
	}
	if len(c.Downloader.BackoffSeconds) != 3 {
		t.Errorf("default backoff: %v", c.Downloader.BackoffSeconds)
	}
	if c.NAS.CheckIntervalSeconds != 30 {
		t.Errorf("default NAS check interval: %d", c.NAS.CheckIntervalSeconds)
	}
	if c.NAS.ReconnectIntervalSeconds != 60 {
		t.Errorf("default NAS reconnect interval: %d", c.NAS.ReconnectIntervalSeconds)
	}
	if c.Mediathek.SyncIntervalHours != 6 || c.Mediathek.WorkerConcurrency != 1 {
		t.Errorf("Mediathek defaults: sync=%d concurrency=%d", c.Mediathek.SyncIntervalHours, c.Mediathek.WorkerConcurrency)
	}
	if c.Mediathek.Enabled {
		t.Error("Mediathek must stay disabled unless explicitly enabled")
	}
}

func TestValidate_MediathekSettings(t *testing.T) {
	c := &Config{}
	c.Provider.BaseURL = "http://x"
	c.Provider.Username = "u"
	c.Provider.Password = "p"
	c.Output.MoviesDir = "/m"
	c.Output.SeriesDir = "/s"
	c.Mediathek.Enabled = true
	if err := c.Validate(); err == nil {
		t.Fatal("enabled Mediathek integration without temp paths should fail")
	}

	c.Mediathek.TempMoviePath = filepath.Join(t.TempDir(), "Mediathek", "Movies")
	c.Mediathek.TempSeriesPath = filepath.Join(t.TempDir(), "Mediathek", "Series")
	if err := c.Validate(); err != nil {
		t.Fatalf("valid Mediathek settings: %v", err)
	}
	c.Mediathek.APIURL = "file:///tmp/query"
	if err := c.Validate(); err == nil {
		t.Fatal("non-HTTP API URL should fail")
	}
}

func TestValidate_NASRequiresBothShares(t *testing.T) {
	c := &Config{}
	c.Provider.BaseURL = "http://x"
	c.Provider.Username = "u"
	c.Provider.Password = "p"
	c.Output.MoviesDir = "/m"
	c.Output.SeriesDir = "/s"
	c.NAS.Enabled = true
	c.NAS.MoviesShare = `\\nas\Movies`
	if err := c.Validate(); err == nil {
		t.Fatal("expected error for missing NAS series_share")
	}
}

func TestValidate_DiscSettings(t *testing.T) {
	c := &Config{}
	c.Provider.BaseURL = "http://x"
	c.Provider.Username = "u"
	c.Provider.Password = "p"
	c.Output.MoviesDir = "/m"
	c.Output.SeriesDir = "/s"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Disc.Enabled {
		t.Fatalf("disc defaults = %+v", c.Disc)
	}

	c.Disc.Enabled = true
	if err := c.Validate(); err == nil {
		t.Fatal("enabled disc settings without drive/staging path should fail")
	}
	c.Disc.Drive = "D:"
	c.Disc.StagingDir = "/tmp/discs"
	if err := c.Validate(); err != nil {
		t.Fatalf("valid disc settings: %v", err)
	}
}

func TestValidate_DiscFileProcessingDefaultsAndFreeMKVPath(t *testing.T) {
	c := &Config{}
	c.Provider.BaseURL = "http://x"
	c.Provider.Username = "u"
	c.Provider.Password = "p"
	c.Output.MoviesDir = "/m"
	c.Output.SeriesDir = "/s"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Disc.FileProcessing.Provider != "ffmpeg" || c.Disc.FileProcessing.TimeoutSeconds != 21600 {
		t.Fatalf("file processing defaults = %+v", c.Disc.FileProcessing)
	}

	c.Disc.FileProcessing.Provider = "freemkv"
	if err := c.Validate(); err == nil {
		t.Fatal("expected FreeMKV configuration without an executable path to fail")
	}
	c.Disc.FileProcessing.FreeMKVPath = filepath.Join(t.TempDir(), "freemkv.exe")
	c.Disc.StagingDir = filepath.Join(t.TempDir(), "staging")
	c.Disc.Drive = "E:"
	if err := c.Validate(); err != nil {
		t.Fatalf("valid FreeMKV configuration: %v", err)
	}
	if runtime.GOOS == "windows" {
		c.Disc.StagingDir = filepath.VolumeName(c.Disc.Drive) + `\staging`
		if err := c.Validate(); err == nil {
			t.Fatal("expected FreeMKV staging on the optical-drive volume to fail")
		}
	}

	c.Disc.FileProcessing.Provider = "unknown"
	if err := c.Validate(); err == nil {
		t.Fatal("expected an unsupported file processor to fail")
	}
}

func TestValidateSelectsFreeMKVWhenExplicitPathIsConfigured(t *testing.T) {
	c := &Config{}
	c.Provider.BaseURL = "http://x"
	c.Provider.Username = "u"
	c.Provider.Password = "p"
	c.Output.MoviesDir = "/m"
	c.Output.SeriesDir = "/s"
	c.Disc.Drive = "E:"
	c.Disc.StagingDir = filepath.Join(t.TempDir(), "staging")
	c.Disc.FileProcessing.FreeMKVPath = filepath.Join(t.TempDir(), "freemkv.exe")

	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Disc.FileProcessing.Provider != "freemkv" {
		t.Fatalf("provider = %q, want freemkv when its executable is configured", c.Disc.FileProcessing.Provider)
	}
}
