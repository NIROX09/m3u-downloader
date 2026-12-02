package plex

import (
	"path/filepath"
	"testing"
)

// fp normalizes a forward-slash path to the host OS separator so tests pass
// on both Unix and Windows.
func fp(p string) string { return filepath.FromSlash(p) }

func TestSanitize(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Normal Title", "Normal Title"},
		{"Bad/Slashes\\Here", "Bad Slashes Here"},
		{`A "quoted" film: part 1`, "A quoted film part 1"},
		{"trailing dots... ", "trailing dots"},
		{"  multiple   spaces  ", "multiple spaces"},
		{"a*b?c<d>e|f", "a b c d e f"},
	}
	for _, c := range cases {
		if got := Sanitize(c.in); got != c.want {
			t.Errorf("Sanitize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestMoviePath(t *testing.T) {
	got := MoviePath("/m", "The Godfather", 1972)
	want := fp("/m/The Godfather (1972)/The Godfather (1972).mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestMoviePath_NoYear(t *testing.T) {
	got := MoviePath("/m", "Untitled", 0)
	want := fp("/m/Untitled/Untitled.mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestEpisodePath(t *testing.T) {
	got := EpisodePath("/s", "Breaking Bad", 1, 1)
	want := fp("/s/Breaking Bad/Season 01/Breaking Bad - S01E01.mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestEpisodePartPathUsesPlexPTSuffix(t *testing.T) {
	got := EpisodePartPath("/s", "Die Bergretter", 14, 2, 1)
	want := filepath.Join("/s", "Die Bergretter", "Season 14", "Die Bergretter - S14E02 - pt1.mkv")
	if got != want {
		t.Fatalf("EpisodePartPath() = %q, want %q", got, want)
	}
}

func TestLegacyEpisodePartPath(t *testing.T) {
	got, ok := LegacyEpisodePartPath(filepath.Join("Season 03", "Show - S03E01 - pt2.mkv"))
	want := filepath.Join("Season 03", "Show - S03E01 - part2.mkv")
	if !ok || got != want {
		t.Fatalf("LegacyEpisodePartPath() = %q, %t; want %q, true", got, ok, want)
	}
	if _, ok := LegacyEpisodePartPath(filepath.Join("Season 03", "Show - S03E01.mkv")); ok {
		t.Fatal("ordinary episode was treated as a multipart episode")
	}
}

func TestMediathekUnnumberedEpisodeUsesSeason00(t *testing.T) {
	got, err := MediathekUnnumberedEpisodePath("/s", "Show", "Folge", 1730000000)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join("/s", "Show", "Season 00", "Show - 2024-10-27 - Folge.mkv")
	if got != want {
		t.Fatalf("MediathekUnnumberedEpisodePath() = %q, want %q", got, want)
	}
}

func TestEpisodePath_DoubleDigitSeason(t *testing.T) {
	got := EpisodePath("/s", "Show", 12, 7)
	want := fp("/s/Show/Season 12/Show - S12E07.mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestMediathekEpisodePathUsesAirDateWhenAvailable(t *testing.T) {
	got, err := MediathekEpisodePath("/s", "Show", "News", 1730000000)
	if err != nil {
		t.Fatal(err)
	}
	want := fp("/s/Show/Show - 2024-10-27 - News.mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestMediathekEpisodePathWithoutAirDate(t *testing.T) {
	got, err := MediathekEpisodePath("/s", "Show", "News", 0)
	if err != nil {
		t.Fatal(err)
	}
	want := fp("/s/Show/Show - News.mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestMovieExtraPath(t *testing.T) {
	got, err := MovieExtraPath("/m", "The Godfather", 1972, "Making Of", "behindthescenes")
	if err != nil {
		t.Fatal(err)
	}
	want := fp("/m/The Godfather (1972)/Making Of-behindthescenes.mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
	for _, test := range []struct {
		category string
		suffix   string
	}{
		{"behindthescenes", "behindthescenes"},
		{"deleted", "deleted"},
		{"featurette", "featurette"},
		{"interview", "interview"},
		{"scene", "scene"},
		{"short", "short"},
		{"trailer", "trailer"},
		{"other", "other"},
	} {
		path, err := MovieExtraPath("/m", "The Godfather", 1972, "Making Of", test.category)
		if err != nil {
			t.Fatalf("MovieExtraPath category %q: %v", test.category, err)
		}
		want := fp("/m/The Godfather (1972)/Making Of-" + test.suffix + ".mkv")
		if path != want {
			t.Errorf("MovieExtraPath category %q = %q, want %q", test.category, path, want)
		}
	}
	for _, invalidTitle := range []string{"", "////"} {
		if _, err := MovieExtraPath("/m", invalidTitle, 1972, "Making Of", "behindthescenes"); err == nil {
			t.Errorf("MovieExtraPath(%q) unexpectedly succeeded", invalidTitle)
		}
	}
}

func TestSeriesExtraPaths(t *testing.T) {
	got, err := SeriesExtraPath("/s", "Chicago Fire", 12, "Season 12 feature", "featurette")
	if err != nil {
		t.Fatal(err)
	}
	want := fp("/s/Chicago Fire/Season 12/Featurettes/Season 12 feature.mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}

	got, err = EpisodeExtraPath("/s", "Chicago Fire", 12, 1, "interview")
	if err != nil {
		t.Fatal(err)
	}
	want = fp("/s/Chicago Fire/Season 12/Chicago Fire - S12E01-interview.mkv")
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestExtractYear(t *testing.T) {
	cases := []struct {
		in       string
		want     int
		wantTrim string
	}{
		{"The Godfather (1972)", 1972, "The Godfather"},
		{"Inception 2010", 2010, "Inception"},
		{"No Year Here", 0, "No Year Here"},
	}
	for _, c := range cases {
		gotYear, gotTitle := ExtractYear(c.in)
		if gotYear != c.want || gotTitle != c.wantTrim {
			t.Errorf("ExtractYear(%q) = (%d,%q), want (%d,%q)",
				c.in, gotYear, gotTitle, c.want, c.wantTrim)
		}
	}
}
