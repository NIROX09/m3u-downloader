package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/catalog"
	"github.com/Thiritin/m3u-downloader/internal/config"
	"github.com/Thiritin/m3u-downloader/internal/disc"
	"github.com/Thiritin/m3u-downloader/internal/downloader"
	"github.com/Thiritin/m3u-downloader/internal/mediathek"
	"github.com/Thiritin/m3u-downloader/internal/nas"
	"github.com/Thiritin/m3u-downloader/internal/pause"
	"github.com/Thiritin/m3u-downloader/internal/remux"
	"github.com/Thiritin/m3u-downloader/internal/service"
	"github.com/Thiritin/m3u-downloader/internal/store"
	"github.com/Thiritin/m3u-downloader/internal/tempcleanup"
	"github.com/Thiritin/m3u-downloader/internal/tui"
	"github.com/Thiritin/m3u-downloader/internal/web"
	"github.com/Thiritin/m3u-downloader/internal/worker"
	"github.com/Thiritin/m3u-downloader/internal/xtream"
)

const usage = `m3u-dl - personal IPTV catalog browser & downloader

Subcommands:
  tui                  Interactive browser & queue manager
  worker               Long-running download worker (launchd target)
  sync                 Force a full catalog refresh
  config               Print active config (with secrets redacted)
  install-service      Install persistent worker and web services
  uninstall-service    Remove persistent worker and web services
    web                Start the browser-based media manager
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]

	switch cmd {
	case "tui":
		exit(runTUI(args))
	case "web":
		exit(runWeb(args))
	case "worker":
		exit(runWorker(args))
	case "sync":
		exit(runSync(args))
	case "config":
		exit(runConfig(args))
	case "install-service":
		exit(runInstallService(args))
	case "uninstall-service":
		exit(runUninstallService(args))
	case "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n%s", cmd, usage)
		os.Exit(2)
	}
}

func exit(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// dataDirPath returns the platform-appropriate state directory.
//
//   - Windows:       %LOCALAPPDATA%/m3u-dl
//   - macOS / Linux: $HOME/.local/share/m3u-dl
func dataDirPath() (string, error) {
	if runtime.GOOS == "windows" {
		dir, err := os.UserCacheDir() // returns %LOCALAPPDATA% on Windows
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "m3u-dl"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "m3u-dl"), nil
}

func loadAll() (*config.Config, *store.Store, *xtream.Client, error) {
	cfgPath, err := config.DefaultPath()
	if err != nil {
		return nil, nil, nil, err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, nil, nil, err
	}
	dataDir, err := dataDirPath()
	if err != nil {
		return nil, nil, nil, err
	}
	st, err := store.Open(filepath.Join(dataDir, "state.db"))
	if err != nil {
		return nil, nil, nil, err
	}
	xc := xtream.NewClient(cfg.Provider.BaseURL, cfg.Provider.Username, cfg.Provider.Password, cfg.Provider.UserAgent)
	pauses := pause.New(st.DB())
	xc.SetAccessGate(func(ctx context.Context) error {
		return pauses.Wait(ctx, "iptv")
	})
	return cfg, st, xc, nil
}

func runTUI(_ []string) error {
	cfg, st, xc, err := loadAll()
	if err != nil {
		return err
	}
	defer st.Close()
	moviesDir := cfg.Output.MoviesDir
	seriesDir := cfg.Output.SeriesDir
	if cfg.NAS.Enabled {
		if cfg.NAS.MoviesMount != "" {
			moviesDir = cfg.NAS.MoviesMount
		}
		if cfg.NAS.SeriesMount != "" {
			seriesDir = cfg.NAS.SeriesMount
		}
	}
	return tui.New(st, xc, moviesDir, seriesDir).Run()
}
func runWeb(_ []string) error {
	cfg, st, xc, err := loadAll()
	if err != nil {
		return err
	}
	defer st.Close()

	enqueueCfg := enqueueConfigFor(cfg)
	server := web.New(st, xc, enqueueCfg)
	if cfg.Mediathek.Enabled {
		client, err := mediathek.NewClient(cfg.Mediathek.APIURL, nil)
		if err != nil {
			return fmt.Errorf("configure MediathekViewWeb client: %w", err)
		}
		server.SetMediathekClient(client)
		server.SetMediathekSynchronizer(&mediathek.Synchronizer{
			Client: client, Store: st, SeriesDir: enqueueCfg.SeriesDir,
		})
	}
	server.SetPauseController(pause.New(st.DB()))
	finalMoviesDir := cfg.Output.MoviesDir
	finalSeriesDir := cfg.Output.SeriesDir
	if cfg.NAS.Enabled {
		if cfg.NAS.MoviesMount != "" {
			finalMoviesDir = cfg.NAS.MoviesMount
		}
		if cfg.NAS.SeriesMount != "" {
			finalSeriesDir = cfg.NAS.SeriesMount
		}
	}
	tempCleaner := &tempcleanup.Cleaner{
		Store: st,
		Roots: map[tempcleanup.Category]string{
			tempcleanup.Movies: cfg.Mediathek.TempMoviePath,
			tempcleanup.Series: cfg.Mediathek.TempSeriesPath,
			tempcleanup.Discs:  cfg.Disc.StagingDir,
		},
		FinalRoots: map[tempcleanup.Category]string{
			tempcleanup.Movies: finalMoviesDir,
			tempcleanup.Series: finalSeriesDir,
		},
	}
	server.SetTempCleaner(tempCleaner)
	go tempCleaner.Run(context.Background(), time.Hour)
	server.SetDiscConfig(cfg.Disc.Enabled, cfg.Disc.Drive, cfg.Disc.StagingDir)
	server.SetDiscReader(&disc.MakeMKVReader{
		Executable: cfg.Disc.MakeMKVPath,
		Drive:      cfg.Disc.Drive,
		Timeout:    time.Duration(cfg.Disc.ReadTimeoutSeconds) * time.Second,
	})
	if cfg.Disc.EpisodeMatchPath != "" {
		server.SetEpisodeMatcher(&disc.EpisodeMatchRunner{
			Executable: cfg.Disc.EpisodeMatchPath,
			Timeout:    time.Duration(cfg.Disc.EpisodeMatchTimeoutSeconds) * time.Second,
		})
	}
	return server.ListenAndServe(cfg.Web.ListenAddr)
}

func runWorker(_ []string) error {
	cfg, st, _, err := loadAll()
	if err != nil {
		return err
	}
	defer st.Close()
	enqueueCfg := enqueueConfigFor(cfg)

	// When run interactively (a TTY on stderr) write logs to the terminal so
	// the user sees what the worker is doing. Under launchd there's no TTY,
	// so we fall back to the on-disk log file (also captured via plist).
	var logger *slog.Logger
	if isStderrTTY() {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	} else {
		logFile, _ := openLogFile()
		logger = slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}

	w := &worker.Worker{
		Store:          st,
		Source:         store.SourceIPTV,
		UserAgent:      cfg.Provider.UserAgent,
		MoviesDir:      cfg.Output.MoviesDir,
		SeriesDir:      cfg.Output.SeriesDir,
		FinalMoviesDir: cfg.Output.MoviesDir,
		FinalSeriesDir: cfg.Output.SeriesDir,
		Remux:          cfg.Downloader.Remux,
		MaxRetries:     cfg.Downloader.MaxRetries,
		BackoffSeconds: cfg.Downloader.BackoffSeconds,
		Logger:         logger,
		Pauses:         pause.New(st.DB()),
		ResolveURL: func(j store.JobRow) (string, error) {
			ext := lookupExt(st, j)
			switch j.Kind {
			case "vod":
				return xtream.VODStreamURL(cfg.Provider.BaseURL, cfg.Provider.Username, cfg.Provider.Password, j.SourceID, ext), nil
			case "episode":
				return xtream.EpisodeStreamURL(cfg.Provider.BaseURL, cfg.Provider.Username, cfg.Provider.Password, j.SourceID, ext), nil
			}
			return "", fmt.Errorf("unknown job kind: %s", j.Kind)
		},
		Sidecars: makeSidecarFn(st, cfg.Provider.UserAgent),
	}
	if cfg.NAS.Enabled {
		if cfg.NAS.MoviesMount != "" {
			w.FinalMoviesDir = cfg.NAS.MoviesMount
		}
		if cfg.NAS.SeriesMount != "" {
			w.FinalSeriesDir = cfg.NAS.SeriesMount
		}
		w.NAS = &nas.Watchdog{
			Movies: nas.Target{
				Name: "movies", Share: cfg.NAS.MoviesShare, Mount: cfg.NAS.MoviesMount, Dir: w.FinalMoviesDir,
			},
			Series: nas.Target{
				Name: "series", Share: cfg.NAS.SeriesShare, Mount: cfg.NAS.SeriesMount, Dir: w.FinalSeriesDir,
			},
			CheckInterval:     time.Duration(cfg.NAS.CheckIntervalSeconds) * time.Second,
			ReconnectInterval: time.Duration(cfg.NAS.ReconnectIntervalSeconds) * time.Second,
			Logger:            logger,
		}
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if cfg.Mediathek.Enabled {
		for _, path := range []string{cfg.Mediathek.TempMoviePath, cfg.Mediathek.TempSeriesPath} {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return fmt.Errorf("create Mediathek temporary directory %q: %w", path, err)
			}
		}
		mediathekClient, err := mediathek.NewClient(cfg.Mediathek.APIURL, nil)
		if err != nil {
			return fmt.Errorf("configure MediathekViewWeb client: %w", err)
		}
		synchronizer := &mediathek.Synchronizer{
			Client: mediathekClient, Store: st, SeriesDir: w.FinalSeriesDir, Logger: logger,
		}
		go func() {
			if err := synchronizer.Run(
				ctx, time.Duration(cfg.Mediathek.SyncIntervalHours)*time.Hour,
			); err != nil && !errors.Is(err, context.Canceled) {
				logger.Error("Mediathek subscription sync stopped", "err", err)
			}
		}()
		mediathekWorker := &worker.Worker{
			Store:          st,
			Source:         store.SourceMediathek,
			Concurrency:    cfg.Mediathek.WorkerConcurrency,
			NoOverwrite:    true,
			UserAgent:      cfg.Provider.UserAgent,
			MoviesDir:      cfg.Mediathek.TempMoviePath,
			SeriesDir:      cfg.Mediathek.TempSeriesPath,
			FinalMoviesDir: w.FinalMoviesDir,
			FinalSeriesDir: w.FinalSeriesDir,
			Remux:          true,
			MaxRetries:     cfg.Downloader.MaxRetries,
			BackoffSeconds: cfg.Downloader.BackoffSeconds,
			Logger:         logger,
			Pauses:         pause.New(st.DB()),
			ResolveURL: func(job store.JobRow) (string, error) {
				item, err := st.GetMediathekItem(context.Background(), int64(job.SourceID))
				if err != nil {
					return "", fmt.Errorf("load Mediathek item %d: %w", job.SourceID, err)
				}
				if item == nil {
					return "", fmt.Errorf("Mediathek item %d no longer exists", job.SourceID)
				}
				videoURL, err := mediathek.PreferredHTTPVideoURL(
					item.VideoHDURL, item.VideoURL, item.VideoLowURL,
				)
				if err != nil {
					return "", fmt.Errorf("Mediathek item %d: %w", job.SourceID, err)
				}
				return videoURL, nil
			},
			Download: func(ctx context.Context, job store.JobRow, streamURL, dest string, progress downloader.ProgressFunc) (bool, error) {
				downloadHLS := func() error {
					if err := remux.ToMKV(ctx, streamURL, dest); err != nil {
						return err
					}
					if info, err := os.Stat(dest); err != nil {
						return fmt.Errorf("verify HLS output: %w", err)
					} else if info.Size() == 0 {
						return errors.New("HLS download produced an empty file")
					} else if progress != nil {
						progress(info.Size(), info.Size())
					}
					return nil
				}

				parsed, err := url.ParseRequestURI(streamURL)
				if err != nil {
					return false, fmt.Errorf("invalid Mediathek video URL: %w", err)
				}
				if strings.EqualFold(filepath.Ext(parsed.Path), ".m3u8") {
					return true, downloadHLS()
				}

				if err := (&downloader.Downloader{UserAgent: cfg.Provider.UserAgent}).Download(
					ctx, streamURL, dest, progress,
				); err != nil {
					return false, err
				}
				file, err := os.Open(dest)
				if err != nil {
					return false, fmt.Errorf("inspect Mediathek download: %w", err)
				}
				header := make([]byte, 256)
				n, readErr := file.Read(header)
				closeErr := file.Close()
				if readErr != nil && !errors.Is(readErr, os.ErrClosed) && n == 0 {
					return false, fmt.Errorf("read Mediathek download header: %w", readErr)
				}
				if closeErr != nil {
					return false, fmt.Errorf("close Mediathek download: %w", closeErr)
				}
				if strings.HasPrefix(strings.TrimSpace(string(header[:n])), "#EXTM3U") {
					if err := os.Remove(dest); err != nil {
						return false, fmt.Errorf("remove downloaded HLS playlist: %w", err)
					}
					return true, downloadHLS()
				}
				return false, nil
			},
		}
		go func() {
			if err := mediathekWorker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				logger.Error("Mediathek worker stopped", "err", err)
			}
		}()
	}

	makeMKVReader := &disc.MakeMKVReader{
		Executable: cfg.Disc.MakeMKVPath,
		Drive:      cfg.Disc.Drive,
		Timeout:    time.Duration(cfg.Disc.ReadTimeoutSeconds) * time.Second,
	}
	discWorker := &disc.Worker{
		Store:     st,
		MoviesDir: enqueueCfg.MoviesDir,
		SeriesDir: enqueueCfg.SeriesDir,
		Logger:    logger,
	}
	if w.NAS != nil {
		discWorker.DestinationCheck = w.NAS.Check
	}

	go func() {
		if err := discWorker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("disc worker stopped", "err", err)
		}
	}()
	if cfg.Disc.Enabled {
		ingestor := &disc.Ingestor{
			Reader: makeMKVReader, Identifier: &disc.TheDiscDBIdentifier{},
			Store: st, StagingDir: cfg.Disc.StagingDir,
			MoviesDir: enqueueCfg.MoviesDir, SeriesDir: enqueueCfg.SeriesDir,
			Logger: logger,
		}
		automaticReader := &disc.AutomaticReader{
			Reader: makeMKVReader, Ingestor: ingestor, Drive: cfg.Disc.Drive,
			PollInterval: time.Duration(cfg.Disc.PollIntervalSeconds) * time.Second,
			Logger:       logger,
		}
		go func() {
			if err := automaticReader.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				logger.Error("automatic disc reader stopped", "err", err)
			}
		}()
	}

	logger.Info("worker starting", "movies", cfg.Output.MoviesDir, "series", cfg.Output.SeriesDir)
	if err := w.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func enqueueConfigFor(cfg *config.Config) catalog.EnqueueConfig {
	enqueueCfg := catalog.EnqueueConfig{
		MoviesDir: cfg.Output.MoviesDir,
		SeriesDir: cfg.Output.SeriesDir,
	}
	if cfg.NAS.Enabled {
		if cfg.NAS.MoviesMount != "" {
			enqueueCfg.MoviesDir = cfg.NAS.MoviesMount + `\`
		}
		if cfg.NAS.SeriesMount != "" {
			enqueueCfg.SeriesDir = cfg.NAS.SeriesMount + `\`
		}
	}
	return enqueueCfg
}

func lookupExt(st *store.Store, j store.JobRow) string {
	ctx := context.Background()
	switch j.Kind {
	case "vod":
		row := st.DB().QueryRowContext(ctx,
			`SELECT COALESCE(container_extension,'mkv') FROM vods WHERE stream_id=?`, j.SourceID)
		var ext string
		_ = row.Scan(&ext)
		if ext == "" {
			ext = "mkv"
		}
		return ext
	case "episode":
		row := st.DB().QueryRowContext(ctx,
			`SELECT COALESCE(container_extension,'mkv') FROM episodes WHERE episode_id=?`, j.SourceID)
		var ext string
		_ = row.Scan(&ext)
		if ext == "" {
			ext = "mkv"
		}
		return ext
	}
	return "mkv"
}

func makeSidecarFn(st *store.Store, ua string) worker.SidecarFn {
	d := &downloader.Downloader{UserAgent: ua}
	return func(ctx context.Context, j store.JobRow) error {
		folder := filepath.Dir(j.DestPath)
		switch j.Kind {
		case "vod":
			row := st.DB().QueryRowContext(ctx, `SELECT COALESCE(stream_icon_url,'') FROM vods WHERE stream_id=?`, j.SourceID)
			var icon string
			_ = row.Scan(&icon)
			if icon != "" {
				_ = d.Download(ctx, icon, filepath.Join(folder, "poster.jpg"), nil)
			}
		case "episode":
			showFolder := filepath.Dir(folder) // one level up from Season NN
			row := st.DB().QueryRowContext(ctx, `
				SELECT COALESCE(s.cover_url,''), COALESCE(s.backdrop_url,'')
				FROM episodes e JOIN series s ON s.series_id=e.series_id
				WHERE e.episode_id=?`, j.SourceID)
			var cover, backdrop string
			_ = row.Scan(&cover, &backdrop)
			if cover != "" {
				_ = d.Download(ctx, cover, filepath.Join(showFolder, "poster.jpg"), nil)
			}
			if backdrop != "" {
				_ = d.Download(ctx, backdrop, filepath.Join(showFolder, "fanart.jpg"), nil)
			}
		}
		return nil
	}
}

func openLogFile() (*os.File, error) {
	logPath, err := logFilePath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
}

// logFilePath returns the platform-appropriate worker log location.
//   - macOS:   $HOME/Library/Logs/m3u-dl.log     (Console.app picks it up)
//   - Linux:   $XDG_STATE_HOME/m3u-dl/m3u-dl.log (default $HOME/.local/state/m3u-dl/m3u-dl.log)
//   - Windows: %LOCALAPPDATA%/m3u-dl/m3u-dl.log
func logFilePath() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Logs", "m3u-dl.log"), nil
	case "windows":
		dir, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "m3u-dl", "m3u-dl.log"), nil
	case "linux":
		if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
			return filepath.Join(dir, "m3u-dl", "m3u-dl.log"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "state", "m3u-dl", "m3u-dl.log"), nil
	default:
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "state", "m3u-dl", "m3u-dl.log"), nil
	}
}

func isStderrTTY() bool {
	fi, err := os.Stderr.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func runSync(_ []string) error {
	cfg, st, xc, err := loadAll()
	if err != nil {
		return err
	}
	defer st.Close()
	enq := catalog.EnqueueConfig{MoviesDir: cfg.Output.MoviesDir, SeriesDir: cfg.Output.SeriesDir}
	if cfg.NAS.Enabled {
		if cfg.NAS.MoviesMount != "" {
			enq.MoviesDir = cfg.NAS.MoviesMount
		}
		if cfg.NAS.SeriesMount != "" {
			enq.SeriesDir = cfg.NAS.SeriesMount
		}
	}
	return catalog.SyncAndRefreshSubscriptions(context.Background(), st, xc, enq, func(stage string, count int) {
		if count > 0 {
			fmt.Printf("[sync] %s (%d)\n", stage, count)
		} else {
			fmt.Printf("[sync] %s\n", stage)
		}
	})
}

func runConfig(_ []string) error {
	cfg, _, _, err := loadAll()
	if err != nil {
		return err
	}
	fmt.Printf("provider.base_url   = %s\n", cfg.Provider.BaseURL)
	fmt.Printf("provider.username   = %s\n", cfg.Provider.Username)
	fmt.Printf("provider.password   = %s\n", strings.Repeat("*", len(cfg.Provider.Password)))
	fmt.Printf("provider.user_agent = %s\n", cfg.Provider.UserAgent)
	fmt.Printf("output.movies_dir   = %s\n", cfg.Output.MoviesDir)
	fmt.Printf("output.series_dir   = %s\n", cfg.Output.SeriesDir)
	return nil
}

func runInstallService(_ []string) error   { return service.Install() }
func runUninstallService(_ []string) error { return service.Uninstall() }
