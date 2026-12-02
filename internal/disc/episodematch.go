package disc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	episodeMatchMaxStdoutBytes = 2 << 20
	episodeMatchMaxStderrBytes = 64 << 10
	episodeMatchAutoThreshold  = 0.93
)

var episodeCodePattern = regexp.MustCompile(`(?i)^S(\d{1,3})E(\d{1,4})(?:-E(\d{1,4}))?$`)

type EpisodeMatchEntry struct {
	File          string   `json:"file"`
	Code          string   `json:"code"`
	Title         string   `json:"title"`
	SeasonNumber  int      `json:"season_number"`
	EpisodeNumber int      `json:"episode_number"`
	EpisodeEnd    int      `json:"episode_end"`
	Confidence    float64  `json:"confidence"`
	Methods       []string `json:"methods"`
	Reasoning     []string `json:"reasoning"`
	AutoApply     bool     `json:"auto_apply"`
	Warnings      []string `json:"warnings,omitempty"`
}

type EpisodeMatchUnassigned struct {
	File                string  `json:"file"`
	Reason              string  `json:"reason"`
	BestGuessEpisode    int     `json:"best_guess_episode"`
	BestGuessConfidence float64 `json:"best_guess_confidence"`
}

type EpisodeMatchPillarReport struct {
	FileName string `json:"file"`
	Pillar   string `json:"pillar"`
	Status   string `json:"status"`
	Detail   string `json:"detail"`
}

type EpisodeMatchReport struct {
	Series        string                     `json:"series"`
	Season        int                        `json:"season"`
	Entries       []EpisodeMatchEntry        `json:"entries"`
	Unassigned    []EpisodeMatchUnassigned   `json:"unassigned"`
	PillarReports []EpisodeMatchPillarReport `json:"pillar_reports"`
	Warnings      []string                   `json:"warnings,omitempty"`
}

type EpisodeMatchRunner struct {
	Executable string
	Timeout    time.Duration

	runCommand func(context.Context, string, []string) ([]byte, []byte, int, error)
}

type episodeMatchJSON struct {
	Series  string `json:"series"`
	Season  int    `json:"season"`
	Entries []struct {
		File       string   `json:"file"`
		Code       string   `json:"code"`
		Title      string   `json:"title"`
		Confidence float64  `json:"confidence"`
		Methods    []string `json:"methods"`
		Reasoning  []string `json:"reasoning"`
	} `json:"entries"`
	Unassigned    []EpisodeMatchUnassigned   `json:"unassigned"`
	PillarReports []EpisodeMatchPillarReport `json:"pillar_reports"`
}

func (r *EpisodeMatchRunner) Match(
	ctx context.Context,
	folder string,
	series string,
	season int,
) (EpisodeMatchReport, error) {
	executable := strings.TrimSpace(r.Executable)
	if executable == "" || !filepath.IsAbs(executable) {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch executable must be an absolute path")
	}
	info, err := os.Stat(executable)
	if err != nil {
		return EpisodeMatchReport{}, fmt.Errorf("inspect EpisodeMatch executable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch executable is not a regular file")
	}
	folder = strings.TrimSpace(folder)
	if folder == "" || !filepath.IsAbs(folder) {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch input folder must be an absolute path")
	}
	folderInfo, err := os.Stat(folder)
	if err != nil {
		return EpisodeMatchReport{}, fmt.Errorf("inspect EpisodeMatch input folder: %w", err)
	}
	if !folderInfo.IsDir() {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch input folder is not a directory")
	}
	series = strings.TrimSpace(series)
	if series == "" || len(series) > 200 {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch series title must contain 1 to 200 characters")
	}
	if season < 0 || season > 999 {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch season must be between 0 and 999")
	}

	args := []string{
		"match", folder,
		"--series", series,
		"--season", strconv.Itoa(season),
		"--depth", "deep",
		"--json",
		"--no-audio",
		"--no-llm",
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 45 * time.Minute
	}
	commandCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stdout, stderr []byte
	var exitCode int
	if r.runCommand != nil {
		stdout, stderr, exitCode, err = r.runCommand(commandCtx, executable, args)
	} else {
		stdout, stderr, exitCode, err = runEpisodeMatchCommand(commandCtx, executable, args)
	}
	if err != nil {
		return EpisodeMatchReport{}, fmt.Errorf("run EpisodeMatch: %w", err)
	}
	if exitCode != 0 && exitCode != 2 {
		detail := strings.TrimSpace(string(stderr))
		if len(detail) > 2048 {
			detail = detail[len(detail)-2048:]
		}
		if detail == "" {
			return EpisodeMatchReport{}, fmt.Errorf("EpisodeMatch exited with code %d", exitCode)
		}
		return EpisodeMatchReport{}, fmt.Errorf("EpisodeMatch exited with code %d: %s", exitCode, detail)
	}

	report, err := parseEpisodeMatchReport(stdout, series, season)
	if err != nil {
		return EpisodeMatchReport{}, err
	}
	return report, nil
}

func runEpisodeMatchCommand(
	ctx context.Context,
	executable string,
	args []string,
) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = filepath.Dir(executable)
	stdout := &boundedBuffer{limit: episodeMatchMaxStdoutBytes}
	stderr := &boundedBuffer{limit: episodeMatchMaxStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	if stdout.overflow || stderr.overflow {
		return nil, nil, -1, errors.New("EpisodeMatch output exceeded its size limit")
	}
	if err := ctx.Err(); err != nil {
		return nil, stderr.Bytes(), -1, err
	}
	if err == nil {
		return stdout.Bytes(), stderr.Bytes(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout.Bytes(), stderr.Bytes(), exitErr.ExitCode(), nil
	}
	return nil, stderr.Bytes(), -1, err
}

func parseEpisodeMatchReport(data []byte, requestedSeries string, requestedSeason int) (EpisodeMatchReport, error) {
	if len(data) == 0 || len(data) > episodeMatchMaxStdoutBytes {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch returned empty or oversized JSON output")
	}
	var raw episodeMatchJSON
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&raw); err != nil {
		return EpisodeMatchReport{}, fmt.Errorf("decode EpisodeMatch JSON: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch returned trailing data after its JSON report")
	}
	if len(raw.Entries) > 500 || len(raw.Unassigned) > 500 || len(raw.PillarReports) > 2000 {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch returned an unreasonable number of results")
	}

	report := EpisodeMatchReport{
		Series: strings.TrimSpace(raw.Series), Season: requestedSeason,
		Entries:       make([]EpisodeMatchEntry, 0, len(raw.Entries)),
		Unassigned:    raw.Unassigned,
		PillarReports: raw.PillarReports,
	}
	if report.Series == "" {
		return EpisodeMatchReport{}, errors.New("EpisodeMatch report is missing its series name")
	}
	if raw.Season != requestedSeason {
		return EpisodeMatchReport{}, fmt.Errorf(
			"EpisodeMatch returned season %d for requested season %d", raw.Season, requestedSeason,
		)
	}
	seriesMatches := strings.EqualFold(report.Series, strings.TrimSpace(requestedSeries))
	if !seriesMatches {
		report.Warnings = append(report.Warnings,
			fmt.Sprintf("EpisodeMatch selected series %q instead of requested series %q; suggestions need manual review.",
				report.Series, requestedSeries))
	}
	seenFiles := make(map[string]struct{}, len(raw.Entries)+len(raw.Unassigned))
	episodeCounts := make(map[string]int, len(raw.Entries))
	for _, entry := range raw.Entries {
		if entry.File == "" || filepath.Base(entry.File) != entry.File ||
			strings.ContainsAny(entry.File, `/\`) || !strings.EqualFold(filepath.Ext(entry.File), ".mkv") {
			return EpisodeMatchReport{}, fmt.Errorf("EpisodeMatch returned an invalid filename %q", entry.File)
		}
		fileKey := strings.ToLower(entry.File)
		if _, exists := seenFiles[fileKey]; exists {
			return EpisodeMatchReport{}, fmt.Errorf("EpisodeMatch returned duplicate results for %q", entry.File)
		}
		seenFiles[fileKey] = struct{}{}
		if entry.Confidence < 0 || entry.Confidence > 1 {
			return EpisodeMatchReport{}, fmt.Errorf(
				"EpisodeMatch returned invalid confidence for %q", entry.File,
			)
		}
		codeMatch := episodeCodePattern.FindStringSubmatch(strings.TrimSpace(entry.Code))
		if len(codeMatch) != 4 {
			return EpisodeMatchReport{}, fmt.Errorf("EpisodeMatch returned unsupported episode code %q", entry.Code)
		}
		codeSeason, err := strconv.Atoi(codeMatch[1])
		if err != nil {
			return EpisodeMatchReport{}, fmt.Errorf("parse EpisodeMatch season code %q: %w", entry.Code, err)
		}
		episodeNumber, err := strconv.Atoi(codeMatch[2])
		if err != nil || episodeNumber < 1 {
			return EpisodeMatchReport{}, fmt.Errorf("parse EpisodeMatch episode code %q", entry.Code)
		}
		episodeEnd := 0
		if codeMatch[3] != "" {
			episodeEnd, err = strconv.Atoi(codeMatch[3])
			if err != nil || episodeEnd < episodeNumber {
				return EpisodeMatchReport{}, fmt.Errorf("parse EpisodeMatch episode range %q", entry.Code)
			}
		}
		suggestion := EpisodeMatchEntry{
			File: entry.File, Code: entry.Code, Title: strings.TrimSpace(entry.Title),
			SeasonNumber: codeSeason, EpisodeNumber: episodeNumber, EpisodeEnd: episodeEnd,
			Confidence: entry.Confidence, Methods: entry.Methods, Reasoning: entry.Reasoning,
		}
		if codeSeason != requestedSeason {
			suggestion.Warnings = append(suggestion.Warnings,
				fmt.Sprintf("Erkannte Staffel %d weicht von der angeforderten Staffel %d ab.", codeSeason, requestedSeason))
		} else if episodeEnd > 0 {
			suggestion.Warnings = append(suggestion.Warnings,
				"EpisodeMatch hat eine Doppelfolge erkannt; die aktuelle Plex-Zuordnung unterstützt nur eine Folgenummer pro Datei.")
		} else if !seriesMatches {
			suggestion.Warnings = append(suggestion.Warnings,
				"Erkannte Serie weicht vom angeforderten Serientitel ab.")
		} else if entry.Confidence >= episodeMatchAutoThreshold {
			suggestion.AutoApply = true
		} else {
			suggestion.Warnings = append(suggestion.Warnings,
				"Konfidenz liegt unter der sicheren Vorschlagsschwelle von 93 Prozent.")
		}
		episodeKey := fmt.Sprintf("%d:%d:%d", codeSeason, episodeNumber, episodeEnd)
		episodeCounts[episodeKey]++
		report.Entries = append(report.Entries, suggestion)
	}
	for _, unassigned := range raw.Unassigned {
		if unassigned.File == "" || filepath.Base(unassigned.File) != unassigned.File ||
			strings.ContainsAny(unassigned.File, `/\`) || !strings.EqualFold(filepath.Ext(unassigned.File), ".mkv") {
			return EpisodeMatchReport{}, fmt.Errorf("EpisodeMatch returned an invalid unassigned filename %q", unassigned.File)
		}
		fileKey := strings.ToLower(unassigned.File)
		if _, exists := seenFiles[fileKey]; exists {
			return EpisodeMatchReport{}, fmt.Errorf("EpisodeMatch returned a file as both assigned and unassigned: %q", unassigned.File)
		}
		seenFiles[fileKey] = struct{}{}
		if unassigned.BestGuessEpisode < 0 || unassigned.BestGuessEpisode > 999999 ||
			unassigned.BestGuessConfidence < 0 || unassigned.BestGuessConfidence > 1 {
			return EpisodeMatchReport{}, fmt.Errorf(
				"EpisodeMatch returned an invalid best guess for %q", unassigned.File,
			)
		}
	}
	for index := range report.Entries {
		entry := report.Entries[index]
		episodeKey := fmt.Sprintf("%d:%d:%d", entry.SeasonNumber, entry.EpisodeNumber, entry.EpisodeEnd)
		if episodeCounts[episodeKey] > 1 {
			report.Entries[index].AutoApply = false
			report.Entries[index].Warnings = append(report.Entries[index].Warnings,
				"Mehrere Dateien wurden derselben Folge zugeordnet; Vorschlag muss manuell geprüft werden.")
		}
	}
	for index := range report.PillarReports {
		if len(report.PillarReports[index].Detail) > 2048 {
			report.PillarReports[index].Detail = report.PillarReports[index].Detail[:2048]
		}
	}
	return report, nil
}
