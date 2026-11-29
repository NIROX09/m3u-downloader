// Package plex builds Plex-canonical file paths and sanitizes titles
// to be macOS filesystem-safe. Pure functions, no I/O.
package plex

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	illegal     = regexp.MustCompile(`[/\\:*?"<>|]`)
	whitespaces = regexp.MustCompile(`\s+`)
	yearRE      = regexp.MustCompile(`\s*\(?(\d{4})\)?\s*$`)
)

// Sanitize strips filesystem-illegal characters, collapses whitespace,
// and trims trailing dots and spaces.
func Sanitize(s string) string {
	s = illegal.ReplaceAllString(s, " ")
	s = whitespaces.ReplaceAllString(s, " ")
	s = strings.Trim(s, ". ")
	return s
}

// ExtractYear pulls a trailing 4-digit year from a title. Returns
// (year, titleWithoutYear). If no year is found, returns (0, original).
func ExtractYear(title string) (int, string) {
	m := yearRE.FindStringSubmatch(title)
	if m == nil {
		return 0, title
	}
	y := 0
	fmt.Sscanf(m[1], "%d", &y)
	if y < 1900 || y > 2100 {
		return 0, title
	}
	return y, strings.TrimSpace(yearRE.ReplaceAllString(title, ""))
}

// MoviePath returns "{root}/{Title} (Year)/{Title} (Year).mkv".
// If year == 0, the " (Year)" suffix is omitted.
func MoviePath(root, title string, year int) string {
	folder := movieFolder(title, year)
	return filepath.Join(root, folder, folder+".mkv")
}

func movieFolder(title string, year int) string {
	t := Sanitize(title)
	if year > 0 {
		return fmt.Sprintf("%s (%d)", t, year)
	}
	return t
}

// EpisodePath returns "{root}/{Show}/Season NN/{Show} - SNNENN.mkv".
func EpisodePath(root, show string, season, episode int) string {
	s := Sanitize(show)
	return filepath.Join(
		root,
		s,
		fmt.Sprintf("Season %02d", season),
		fmt.Sprintf("%s - S%02dE%02d.mkv", s, season, episode),
	)
}

func EpisodePartPath(root, show string, season, episode, part int) string {
	path := EpisodePath(root, show, season, episode)
	if part < 1 {
		return path
	}
	extension := filepath.Ext(path)
	return strings.TrimSuffix(path, extension) + fmt.Sprintf(" - pt%d", part) + extension
}

func LegacyEpisodePartPath(path string) (string, bool) {
	extension := filepath.Ext(path)
	stem := strings.TrimSuffix(filepath.Base(path), extension)
	marker := " - pt"
	index := strings.LastIndex(stem, marker)
	if index < 0 {
		return "", false
	}
	part := stem[index+len(marker):]
	number, err := strconv.Atoi(part)
	if err != nil || number < 1 {
		return "", false
	}
	legacy := stem[:index] + " - part" + part + extension
	return filepath.Join(filepath.Dir(path), legacy), true
}

func MediathekEpisodePath(root, show, title string, timestamp int64) (string, error) {
	series := Sanitize(show)
	episodeTitle := Sanitize(title)
	if series == "" || episodeTitle == "" {
		return "", fmt.Errorf("series and episode titles are required")
	}
	name := series + " - " + episodeTitle
	if timestamp > 0 {
		name = series + " - " + time.Unix(timestamp, 0).UTC().Format("2006-01-02") + " - " + episodeTitle
	}
	return filepath.Join(root, series, name+".mkv"), nil
}

func MediathekUnnumberedEpisodePath(root, show, title string, timestamp int64) (string, error) {
	series := Sanitize(show)
	episodeTitle := Sanitize(title)
	if series == "" || episodeTitle == "" {
		return "", fmt.Errorf("series and episode titles are required")
	}
	name := series + " - " + episodeTitle
	if timestamp > 0 {
		name = series + " - " + time.Unix(timestamp, 0).UTC().Format("2006-01-02") + " - " + episodeTitle
	}
	return filepath.Join(root, series, "Season 00", name+".mkv"), nil
}

var extraCategories = map[string]struct {
	movieSuffix string
	directory   string
}{
	"behindthescenes": {movieSuffix: "behindthescenes", directory: "Behind The Scenes"},
	"deleted":         {movieSuffix: "deleted", directory: "Deleted Scenes"},
	"featurette":      {movieSuffix: "featurette", directory: "Featurettes"},
	"interview":       {movieSuffix: "interview", directory: "Interviews"},
	"scene":           {movieSuffix: "scene", directory: "Scenes"},
	"short":           {movieSuffix: "short", directory: "Shorts"},
	"trailer":         {movieSuffix: "trailer", directory: "Trailers"},
	"other":           {movieSuffix: "other", directory: "Other"},
}

func MovieExtraPath(root, title string, year int, extraName, category string) (string, error) {
	extra, ok := extraCategories[category]
	if !ok {
		return "", fmt.Errorf("unsupported Plex extra category %q", category)
	}
	if Sanitize(title) == "" || year < 0 {
		return "", fmt.Errorf("movie title and a non-negative year are required")
	}
	name := Sanitize(extraName)
	if name == "" {
		return "", fmt.Errorf("extra name is required")
	}
	return filepath.Join(root, movieFolder(title, year), name+"-"+extra.movieSuffix+".mkv"), nil
}

func SeriesExtraPath(root, show string, season int, extraName, category string) (string, error) {
	extra, ok := extraCategories[category]
	if !ok {
		return "", fmt.Errorf("unsupported Plex extra category %q", category)
	}
	name := Sanitize(extraName)
	series := Sanitize(show)
	if name == "" || series == "" {
		return "", fmt.Errorf("series and extra names are required")
	}
	parent := filepath.Join(root, series)
	if season > 0 {
		parent = filepath.Join(parent, fmt.Sprintf("Season %02d", season))
	}
	return filepath.Join(parent, extra.directory, name+".mkv"), nil
}

func EpisodeExtraPath(root, show string, season, episode int, category string) (string, error) {
	extra, ok := extraCategories[category]
	if !ok {
		return "", fmt.Errorf("unsupported Plex extra category %q", category)
	}
	if season < 0 || episode < 1 {
		return "", fmt.Errorf("episode extras require a non-negative season and positive episode")
	}
	episodePath := EpisodePath(root, show, season, episode)
	extension := filepath.Ext(episodePath)
	name := strings.TrimSuffix(episodePath, extension)
	return name + "-" + extra.movieSuffix + extension, nil
}
