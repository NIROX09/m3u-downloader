package mediathek

import (
	"regexp"
	"strconv"
	"strings"
)

type EpisodeTitle struct {
	SeasonNumber  int
	EpisodeNumber int
	PartNumber    int
	Title         string
	Numbered      bool
	Special       bool
}

var (
	seasonEpisodePattern = regexp.MustCompile(`(?i)\(?\s*S(\d{1,2})\s*/\s*E(\d{1,3})\s*\)?`)
	staffelFolgePattern  = regexp.MustCompile(`(?i)\bStaffel\s*(\d{1,2})[^\d]{1,16}Folge\s*(\d{1,3})\b`)
	topicSeasonPattern   = regexp.MustCompile(`(?i)\bStaffel\s*(\d{1,2})\b`)
	relativeEpisode      = regexp.MustCompile(`(?i)\(\s*(\d{1,3})\s*/\s*\d{1,3}\s*\)\s*:?`)
	partNumberPattern    = regexp.MustCompile(`(?i)\s+\((1|2)\)\s*$`)
	specialPattern       = regexp.MustCompile(`(?i)(?:^|[\s:-])special(?:\s*\([^)]*\))?$`)
)

func ParseEpisodeTitle(topic, title string) EpisodeTitle {
	parsed := EpisodeTitle{Title: strings.TrimSpace(title)}
	if match := seasonEpisodePattern.FindStringSubmatchIndex(title); match != nil {
		parsed.SeasonNumber = parseNumber(title[match[2]:match[3]])
		parsed.EpisodeNumber = parseNumber(title[match[4]:match[5]])
		parsed.Numbered = parsed.EpisodeNumber > 0
		parsed.Title = strings.TrimSpace(title[:match[0]])
		parsed.PartNumber = stripPartNumber(&parsed.Title)
		applySpecialSeason(&parsed)
		return parsed
	}

	if match := staffelFolgePattern.FindStringSubmatchIndex(title); match != nil {
		parsed.SeasonNumber = parseNumber(title[match[2]:match[3]])
		parsed.EpisodeNumber = parseNumber(title[match[4]:match[5]])
		parsed.Numbered = parsed.EpisodeNumber > 0
		parsed.Title = strings.TrimSpace(title[:match[0]])
		applySpecialSeason(&parsed)
		return parsed
	}

	topicSeason := topicSeasonPattern.FindStringSubmatch(topic)
	relative := relativeEpisode.FindStringSubmatchIndex(title)
	if len(topicSeason) == 2 && relative != nil {
		parsed.SeasonNumber = parseNumber(topicSeason[1])
		parsed.EpisodeNumber = parseNumber(title[relative[2]:relative[3]])
		parsed.Numbered = parsed.SeasonNumber > 0 && parsed.EpisodeNumber > 0
		parsed.Title = strings.TrimSpace(title[relative[1]:])
		applySpecialSeason(&parsed)
		return parsed
	}
	applySpecialSeason(&parsed)
	return parsed
}

func applySpecialSeason(parsed *EpisodeTitle) {
	parsed.Special = specialPattern.MatchString(parsed.Title)
	if parsed.Special {
		parsed.SeasonNumber = 0
	}
}

func IsAudioDescription(title string) bool {
	return strings.Contains(strings.ToLower(title), "(audiodeskription)")
}

func stripPartNumber(title *string) int {
	match := partNumberPattern.FindStringSubmatchIndex(*title)
	if match == nil {
		return 0
	}
	part := parseNumber((*title)[match[2]:match[3]])
	*title = strings.TrimSpace((*title)[:match[0]])
	return part
}

func parseNumber(value string) int {
	number, _ := strconv.Atoi(value)
	return number
}
