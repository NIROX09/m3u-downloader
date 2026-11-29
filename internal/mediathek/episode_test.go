package mediathek

import "testing"

func TestParseEpisodeTitle(t *testing.T) {
	tests := []struct {
		name       string
		topic      string
		title      string
		season     int
		episode    int
		part       int
		cleanTitle string
		numbered   bool
		special    bool
	}{
		{
			name:  "ZDF split part one",
			topic: "Die Bergretter", title: "Altes Eisen (1) (S14/E02)",
			season: 14, episode: 2, part: 1, cleanTitle: "Altes Eisen", numbered: true,
		},
		{
			name:  "ZDF split part two",
			topic: "Die Bergretter", title: "Altes Eisen (2) (S14/E02)",
			season: 14, episode: 2, part: 2, cleanTitle: "Altes Eisen", numbered: true,
		},
		{
			name:  "special is assigned to season zero",
			topic: "Die Bergretter", title: "Die Zeit, die bleibt - Special (S01/E01)",
			season: 0, episode: 1, cleanTitle: "Die Zeit, die bleibt - Special",
			numbered: true, special: true,
		},
		{
			name:  "special in a regular title is not a special episode",
			topic: "Show", title: "Special Ops (S01/E01)",
			season: 1, episode: 1, cleanTitle: "Special Ops", numbered: true,
		},
		{
			name:  "ORF season and episode",
			topic: "Die Bergretter Staffel 18", title: "Die Bergretter (4/7): Niemandskind",
			season: 18, episode: 4, cleanTitle: "Niemandskind", numbered: true,
		},
		{
			name:  "unknown numbering",
			topic: "Die Bergretter", title: "Neue Folge",
			cleanTitle: "Neue Folge",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := ParseEpisodeTitle(test.topic, test.title)
			if got.SeasonNumber != test.season || got.EpisodeNumber != test.episode ||
				got.PartNumber != test.part || got.Title != test.cleanTitle ||
				got.Numbered != test.numbered || got.Special != test.special {
				t.Fatalf("ParseEpisodeTitle() = %+v", got)
			}
		})
	}
}

func TestIsAudioDescription(t *testing.T) {
	if !IsAudioDescription("Titel (Audiodeskription)") ||
		!IsAudioDescription("Titel (AUDIODESKRIPTION)") {
		t.Fatal("Audiodescription tag was not recognized")
	}
	if IsAudioDescription("Titel (Untertitel)") {
		t.Fatal("unrelated tag was treated as audiodescription")
	}
}
