package main

import (
	"testing"

	"github.com/Thiritin/m3u-downloader/internal/config"
)

func TestEnqueueConfigForUsesNASMounts(t *testing.T) {
	cfg := &config.Config{}
	cfg.Output.MoviesDir = `C:\Media\Movies`
	cfg.Output.SeriesDir = `C:\Media\Series`
	cfg.NAS.Enabled = true
	cfg.NAS.MoviesMount = "Z:"
	cfg.NAS.SeriesMount = "Y:"

	got := enqueueConfigFor(cfg)
	if got.MoviesDir != `Z:\` || got.SeriesDir != `Y:\` {
		t.Fatalf("NAS library roots = (%q, %q), want (%q, %q)",
			got.MoviesDir, got.SeriesDir, `Z:\`, `Y:\`)
	}
}
