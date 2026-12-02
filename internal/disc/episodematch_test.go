package disc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestEpisodeMatchRunnerUsesReadOnlyDeepScanAndParsesSuggestions(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "episodematch.exe")
	if err := os.WriteFile(executable, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	var gotArgs []string
	runner := &EpisodeMatchRunner{
		Executable: executable,
		runCommand: func(_ context.Context, gotExecutable string, args []string) ([]byte, []byte, int, error) {
			if gotExecutable != executable {
				t.Fatalf("executable = %q, want %q", gotExecutable, executable)
			}
			gotArgs = append([]string(nil), args...)
			return []byte(`{
				"series":"Example Show","season":2,
				"entries":[{"file":"D1_t00.mkv","code":"S02E04","title":"Episode 4",
					"confidence":0.95,"methods":["visual","subtitles"],"reasoning":["title card matched"]}],
				"unassigned":[{"file":"D1_t01.mkv","reason":"conflicting evidence",
					"best_guess_episode":5,"best_guess_confidence":0.61}],
				"pillar_reports":[{"file":"D1_t00.mkv","pillar":"visual","status":"ok","detail":"title card"}]
			}`), nil, 2, nil
		},
	}

	report, err := runner.Match(context.Background(), folder, "Example Show", 2)
	if err != nil {
		t.Fatal(err)
	}
	if report.Series != "Example Show" || report.Season != 2 || len(report.Entries) != 1 ||
		len(report.Unassigned) != 1 || len(report.PillarReports) != 1 {
		t.Fatalf("report = %+v", report)
	}
	entry := report.Entries[0]
	if entry.File != "D1_t00.mkv" || entry.SeasonNumber != 2 || entry.EpisodeNumber != 4 ||
		entry.Confidence != 0.95 || !entry.AutoApply {
		t.Fatalf("suggestion = %+v", entry)
	}
	if len(gotArgs) == 0 || !reflect.DeepEqual(gotArgs, []string{
		"match", folder, "--series", "Example Show", "--season", "2",
		"--depth", "deep", "--json", "--no-audio", "--no-llm",
	}) {
		t.Fatalf("EpisodeMatch args = %v", gotArgs)
	}
	for _, arg := range gotArgs {
		if arg == "--rename" || arg == "--tag" {
			t.Fatalf("read-only scan included mutating flag %q", arg)
		}
	}
}

func TestEpisodeMatchRunnerWithholdsDuplicateAndLowConfidenceSuggestions(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "episodematch.exe")
	if err := os.WriteFile(executable, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &EpisodeMatchRunner{
		Executable: executable,
		runCommand: func(context.Context, string, []string) ([]byte, []byte, int, error) {
			return []byte(`{
				"series":"Example Show","season":1,
				"entries":[
					{"file":"a.mkv","code":"S01E01","confidence":0.99},
					{"file":"b.mkv","code":"S1E1","confidence":0.99},
					{"file":"c.mkv","code":"S01E03","confidence":0.92},
					{"file":"d.mkv","code":"S01E04-E05","confidence":0.99}
				],"unassigned":[],"pillar_reports":[]
			}`), nil, 0, nil
		},
	}
	report, err := runner.Match(context.Background(), t.TempDir(), "Example Show", 1)
	if err != nil {
		t.Fatal(err)
	}
	if report.Entries[0].AutoApply || report.Entries[1].AutoApply ||
		report.Entries[2].AutoApply || report.Entries[3].AutoApply {
		t.Fatalf("unsafe suggestions were marked for prefill: %+v", report.Entries)
	}
	if len(report.Entries[0].Warnings) == 0 || len(report.Entries[2].Warnings) == 0 {
		t.Fatalf("expected duplicate and low-confidence warnings: %+v", report.Entries)
	}
	if report.Entries[3].EpisodeEnd != 5 || len(report.Entries[3].Warnings) == 0 {
		t.Fatalf("double episode wasn't retained as a manual-review suggestion: %+v", report.Entries[3])
	}
}

func TestParseEpisodeMatchReportWithholdsDifferentCanonicalSeries(t *testing.T) {
	report, err := parseEpisodeMatchReport([]byte(`{
		"series":"Different Show","season":1,
		"entries":[{"file":"a.mkv","code":"S01E01","confidence":0.99}],
		"unassigned":[],"pillar_reports":[]
	}`), "Requested Show", 1)
	if err != nil {
		t.Fatal(err)
	}
	if report.Series != "Different Show" || len(report.Warnings) == 0 ||
		report.Entries[0].AutoApply || len(report.Entries[0].Warnings) == 0 {
		t.Fatalf("canonical series mismatch was not withheld: %+v", report)
	}
}

func TestEpisodeMatchRunnerRejectsMalformedOutputAndInvalidPaths(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "episodematch.exe")
	if err := os.WriteFile(executable, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		output string
		folder string
	}{
		{name: "unknown filename", folder: t.TempDir(), output: `{"entries":[{"file":"../outside.mkv","code":"S01E01","confidence":0.99}]}`},
		{name: "unsupported code", folder: t.TempDir(), output: `{"entries":[{"file":"a.mkv","code":"not-an-episode","confidence":0.99}]}`},
		{name: "duplicate filename", folder: t.TempDir(), output: `{"entries":[{"file":"a.mkv","code":"S01E01","confidence":0.99},{"file":"a.mkv","code":"S01E02","confidence":0.99}]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runner := &EpisodeMatchRunner{
				Executable: executable,
				runCommand: func(context.Context, string, []string) ([]byte, []byte, int, error) {
					return []byte(test.output), nil, 0, nil
				},
			}
			if _, err := runner.Match(context.Background(), test.folder, "Example Show", 1); err == nil {
				t.Fatal("expected invalid EpisodeMatch output to fail")
			}
		})
	}

	runner := &EpisodeMatchRunner{Executable: "episodematch.exe"}
	if _, err := runner.Match(context.Background(), t.TempDir(), "Example Show", 1); err == nil {
		t.Fatal("relative executable path should fail")
	}

	runner = &EpisodeMatchRunner{
		Executable: executable,
		runCommand: func(context.Context, string, []string) ([]byte, []byte, int, error) {
			return nil, nil, -1, errors.New("cancelled")
		},
	}
	if _, err := runner.Match(context.Background(), t.TempDir(), "Example Show", 1); err == nil {
		t.Fatal("command error should be surfaced")
	}
}
