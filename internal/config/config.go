// Package config loads and validates the m3u-dl TOML configuration file.
package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Provider struct {
		BaseURL   string `toml:"base_url"`
		Username  string `toml:"username"`
		Password  string `toml:"password"`
		UserAgent string `toml:"user_agent"`
	} `toml:"provider"`
	Web struct {
		ListenAddr string `toml:"listen_addr"`
	} `toml:"web"`
	Output struct {
		MoviesDir string `toml:"movies_dir"`
		SeriesDir string `toml:"series_dir"`
	} `toml:"output"`
	Downloader struct {
		Remux          bool  `toml:"remux"`
		MaxRetries     int   `toml:"max_retries"`
		BackoffSeconds []int `toml:"backoff_seconds"`
	} `toml:"downloader"`
	NAS struct {
		Enabled                  bool   `toml:"enabled"`
		MoviesShare              string `toml:"movies_share"`
		SeriesShare              string `toml:"series_share"`
		MoviesMount              string `toml:"movies_mount"`
		SeriesMount              string `toml:"series_mount"`
		CheckIntervalSeconds     int    `toml:"check_interval_seconds"`
		ReconnectIntervalSeconds int    `toml:"reconnect_interval_seconds"`
	} `toml:"nas"`
	Disc struct {
		Enabled                    bool   `toml:"enabled"`
		Drive                      string `toml:"drive"`
		StagingDir                 string `toml:"staging_dir"`
		MakeMKVPath                string `toml:"makemkv_path"`
		EpisodeMatchPath           string `toml:"episode_match_path"`
		EpisodeMatchTimeoutSeconds int    `toml:"episode_match_timeout_seconds"`
		ReadTimeoutSeconds         int    `toml:"read_timeout_seconds"`
		PollIntervalSeconds        int    `toml:"poll_interval_seconds"`
	} `toml:"disc"`
	Mediathek struct {
		Enabled           bool   `toml:"enabled"`
		APIURL            string `toml:"api_url"`
		SyncIntervalHours int    `toml:"sync_interval_hours"`
		WorkerConcurrency int    `toml:"worker_concurrency"`
		TempMoviePath     string `toml:"temp_movie_path"`
		TempSeriesPath    string `toml:"temp_series_path"`
	} `toml:"mediathek"`
}

// DefaultPath returns the platform-appropriate config path.
//
//   - Windows:       %APPDATA%/m3u-dl/config.toml
//   - macOS / Linux: $HOME/.config/m3u-dl/config.toml
//
// macOS uses the XDG path (not Library/Application Support) so config
// stays consistent between the two Unix-like platforms.
func DefaultPath() (string, error) {
	if runtime.GOOS == "windows" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "m3u-dl", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "m3u-dl", "config.toml"), nil
}

// Load reads, parses, and validates a config file.
func Load(path string) (*Config, error) {
	var c Config
	if _, err := toml.DecodeFile(path, &c); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Validate fills defaults and returns an error if required fields are missing.
func (c *Config) Validate() error {
	if c.Web.ListenAddr == "" {
		c.Web.ListenAddr = "0.0.0.0:8765"
	}
	if c.Provider.BaseURL == "" {
		return fmt.Errorf("provider.base_url is required")
	}
	if c.Provider.Username == "" {
		return fmt.Errorf("provider.username is required")
	}
	if c.Provider.Password == "" {
		return fmt.Errorf("provider.password is required")
	}
	if c.Output.MoviesDir == "" {
		return fmt.Errorf("output.movies_dir is required")
	}
	if c.Output.SeriesDir == "" {
		return fmt.Errorf("output.series_dir is required")
	}
	if c.Provider.UserAgent == "" {
		c.Provider.UserAgent = "LimePlayer"
	}
	if c.Downloader.MaxRetries == 0 {
		c.Downloader.MaxRetries = 3
	}
	if len(c.Downloader.BackoffSeconds) == 0 {
		c.Downloader.BackoffSeconds = []int{5, 30, 120}
	}
	if c.NAS.CheckIntervalSeconds == 0 {
		c.NAS.CheckIntervalSeconds = 30
	}
	if c.NAS.ReconnectIntervalSeconds == 0 {
		c.NAS.ReconnectIntervalSeconds = 60
	}
	if c.Disc.ReadTimeoutSeconds == 0 {
		c.Disc.ReadTimeoutSeconds = 6 * 60 * 60
	}
	if c.Disc.ReadTimeoutSeconds < 1 || c.Disc.ReadTimeoutSeconds > 24*60*60 {
		return fmt.Errorf("disc.read_timeout_seconds must be between 1 and 86400")
	}
	if c.Disc.PollIntervalSeconds == 0 {
		c.Disc.PollIntervalSeconds = 5
	}
	if c.Disc.PollIntervalSeconds < 1 || c.Disc.PollIntervalSeconds > 300 {
		return fmt.Errorf("disc.poll_interval_seconds must be between 1 and 300")
	}
	if c.Disc.EpisodeMatchTimeoutSeconds == 0 {
		c.Disc.EpisodeMatchTimeoutSeconds = 45 * 60
	}
	if c.Disc.EpisodeMatchTimeoutSeconds < 1 || c.Disc.EpisodeMatchTimeoutSeconds > 6*60*60 {
		return fmt.Errorf("disc.episode_match_timeout_seconds must be between 1 and 21600")
	}
	if strings.TrimSpace(c.Disc.EpisodeMatchPath) != "" && !filepath.IsAbs(c.Disc.EpisodeMatchPath) {
		return fmt.Errorf("disc.episode_match_path must be an absolute path")
	}
	if c.Mediathek.SyncIntervalHours == 0 {
		c.Mediathek.SyncIntervalHours = 6
	}
	if c.Mediathek.WorkerConcurrency == 0 {
		c.Mediathek.WorkerConcurrency = 1
	}
	if c.Mediathek.SyncIntervalHours < 1 {
		return fmt.Errorf("mediathek.sync_interval_hours must be at least 1")
	}
	if c.Mediathek.WorkerConcurrency < 1 {
		return fmt.Errorf("mediathek.worker_concurrency must be at least 1")
	}
	if c.Mediathek.APIURL != "" {
		apiURL, err := url.ParseRequestURI(c.Mediathek.APIURL)
		if err != nil || apiURL.Host == "" || (apiURL.Scheme != "https" && apiURL.Scheme != "http") {
			return fmt.Errorf("mediathek.api_url must be an HTTP or HTTPS URL")
		}
	}
	if c.Mediathek.Enabled {
		for _, path := range []struct {
			name  string
			value string
		}{
			{name: "mediathek.temp_movie_path", value: c.Mediathek.TempMoviePath},
			{name: "mediathek.temp_series_path", value: c.Mediathek.TempSeriesPath},
		} {
			if strings.TrimSpace(path.value) == "" || !filepath.IsAbs(path.value) {
				return fmt.Errorf("%s must be an absolute local path when mediathek.enabled is true", path.name)
			}
			if runtime.GOOS == "windows" && strings.HasPrefix(path.value, `\\`) {
				return fmt.Errorf("%s must be local, not a network path", path.name)
			}
		}
		sameTempPath := filepath.Clean(c.Mediathek.TempMoviePath) == filepath.Clean(c.Mediathek.TempSeriesPath)
		if runtime.GOOS == "windows" {
			sameTempPath = strings.EqualFold(filepath.Clean(c.Mediathek.TempMoviePath), filepath.Clean(c.Mediathek.TempSeriesPath))
		}
		if sameTempPath {
			return fmt.Errorf("mediathek movie and series temp paths must be different")
		}
	}
	if c.Disc.Enabled {
		if strings.TrimSpace(c.Disc.Drive) == "" {
			return fmt.Errorf("disc.drive is required when disc.enabled is true")
		}
		if strings.TrimSpace(c.Disc.StagingDir) == "" || !filepath.IsAbs(c.Disc.StagingDir) {
			return fmt.Errorf("disc.staging_dir must be an absolute path when disc.enabled is true")
		}
		if strings.TrimSpace(c.Disc.MakeMKVPath) == "" || !filepath.IsAbs(c.Disc.MakeMKVPath) {
			return fmt.Errorf("disc.makemkv_path must be an absolute path when disc.enabled is true")
		}
		if runtime.GOOS == "windows" {
			driveVolume := filepath.VolumeName(c.Disc.Drive)
			stagingVolume := filepath.VolumeName(c.Disc.StagingDir)
			if driveVolume == "" {
				return fmt.Errorf("disc.drive must identify a Windows drive volume when disc.enabled is true")
			}
			if stagingVolume == "" || strings.HasPrefix(c.Disc.StagingDir, `\\`) {
				return fmt.Errorf("disc.staging_dir must use a local Windows drive volume when disc.enabled is true")
			}
			if strings.EqualFold(driveVolume, stagingVolume) {
				return fmt.Errorf("disc.staging_dir must not use the configured optical-drive volume")
			}
		}
		if c.Disc.StagingDir == "" {
			return fmt.Errorf("disc.staging_dir is required when disc.enabled is true")
		}
	}
	if c.NAS.Enabled {
		if c.NAS.MoviesShare == "" {
			return fmt.Errorf("nas.movies_share is required when nas.enabled is true")
		}
		if c.NAS.SeriesShare == "" {
			return fmt.Errorf("nas.series_share is required when nas.enabled is true")
		}
	}
	return nil
}
