package disc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseBluRayPlaylist(t *testing.T) {
	data := make([]byte, 52)
	copy(data[:4], "MPLS")
	binary.BigEndian.PutUint32(data[8:12], 20)
	binary.BigEndian.PutUint32(data[20:24], 28)
	binary.BigEndian.PutUint16(data[26:28], 1)
	binary.BigEndian.PutUint16(data[30:32], 20)
	copy(data[32:37], "00001")
	binary.BigEndian.PutUint32(data[44:48], 45000)
	binary.BigEndian.PutUint32(data[48:52], 90000)

	playlist, err := parseBluRayPlaylist("00080.mpls", data)
	if err != nil {
		t.Fatal(err)
	}
	if playlist.File != "00080.mpls" || playlist.Duration != 1 ||
		!reflect.DeepEqual(playlist.Segments, []string{"00001"}) {
		t.Fatalf("parsed playlist = %+v", playlist)
	}
}

func TestParseBluRayPlaylistRejectsInvalidTimeRange(t *testing.T) {
	data := make([]byte, 52)
	copy(data[:4], "MPLS")
	binary.BigEndian.PutUint32(data[8:12], 20)
	binary.BigEndian.PutUint32(data[20:24], 28)
	binary.BigEndian.PutUint16(data[26:28], 1)
	binary.BigEndian.PutUint16(data[30:32], 20)
	copy(data[32:37], "00001")
	binary.BigEndian.PutUint32(data[44:48], 90000)
	binary.BigEndian.PutUint32(data[48:52], 45000)

	if _, err := parseBluRayPlaylist("00080.mpls", data); err == nil {
		t.Fatal("expected reversed MPLS playback times to fail")
	}
}

func TestMatchDiscRecordRequiresUniqueStructuralAndRuntimeMatch(t *testing.T) {
	record := discDBRecord{
		Title: "Example Series",
		Kind:  "tv",
		Titles: []discDBTitle{{
			SourceFile: "00080.mpls",
			Segments:   []string{"00001", "00002"},
			Duration:   3600,
			Item:       discDBItem{Title: "Episode 2", Kind: "episode", Season: 1, Episode: 2},
		}},
	}
	playlists := map[string]bluRayPlaylist{
		"00080.mpls": {
			File: "00080.mpls", Segments: []string{"00001", "00002"}, Duration: 3600,
		},
	}
	titles := []Title{{StagedFile: "title_t00.mkv", DurationSec: 3600}}
	got := matchDiscRecord(record, playlists, nil, titles)
	match, exists := got["title_t00.mkv"]
	if !exists || match.ItemType != "episode" || match.SeriesTitle != "Example Series" ||
		match.SeasonNumber != 1 || match.EpisodeNumber != 2 || match.Confidence != "high" {
		t.Fatalf("identified title = %+v, exists=%t", match, exists)
	}

	playlists["00080.mpls"] = bluRayPlaylist{
		File: "00080.mpls", Segments: []string{"00009"}, Duration: 3600,
	}
	if got := matchDiscRecord(record, playlists, nil, titles); len(got) != 0 {
		t.Fatalf("mismatched segment sequence was assigned: %+v", got)
	}

	playlists["00080.mpls"] = bluRayPlaylist{
		File: "00080.mpls", Segments: []string{"00001", "00002"}, Duration: 3600,
	}
	titles = append(titles, Title{StagedFile: "title_t01.mkv", DurationSec: 3600})
	if got := matchDiscRecord(record, playlists, nil, titles); len(got) != 0 {
		t.Fatalf("ambiguous MakeMKV runtime was assigned: %+v", got)
	}
}

func TestMatchDiscRecordMatchesDirectM2TSSources(t *testing.T) {
	tests := []struct {
		filename      string
		title         string
		kind          string
		extraCategory string
		duration      int
		size          int64
	}{
		{"00635.m2ts", "Cleared For Take Off", "Extra", "featurette", 555, 1422391296},
		{"00636.m2ts", "Breaking New Ground - Filming Top Gun: Maverick", "Extra", "behindthescenes", 476, 1217992704},
		{"00637.m2ts", "A Love Letter To Aviation", "Extra", "featurette", 288, 740769792},
		{"00638.m2ts", "Forging The Dark Star", "Extra", "featurette", 451, 1160706048},
		{"00639.m2ts", "Hold My Hand", "Music", "other", 232, 549328896},
		{"00640.m2ts", "I Ain't Worried", "Music", "other", 157, 370028544},
	}
	record := discDBRecord{Title: "Top Gun: Maverick", Kind: "movie"}
	streamFiles := make(map[string]int64, len(tests))
	titles := make([]Title, 0, len(tests))
	for index, test := range tests {
		record.Titles = append(record.Titles, discDBTitle{
			SourceFile: test.filename,
			Segments:   []string{strings.TrimSuffix(test.filename, ".m2ts")},
			Duration:   float64(test.duration),
			SizeBytes:  test.size,
			Item:       discDBItem{Title: test.title, Kind: test.kind},
		})
		streamFiles[test.filename] = test.size
		titles = append(titles, Title{
			StagedFile:  fmt.Sprintf("title_t%02d.mkv", index),
			DurationSec: int64(test.duration),
			SizeBytes:   test.size,
		})
	}

	got := matchDiscRecord(record, map[string]bluRayPlaylist{}, streamFiles, titles)
	if len(got) != len(tests) {
		t.Fatalf("identified %d titles, want %d: %+v", len(got), len(tests), got)
	}
	for index, test := range tests {
		match, found := got[fmt.Sprintf("title_t%02d.mkv", index)]
		if !found || match.ItemType != "extra" || match.Title != test.title ||
			match.Confidence != "high" || match.ExtraCategory != test.extraCategory ||
			match.DiscSourceFilename != test.filename {
			t.Errorf("identification for %s = %+v, found=%t", test.filename, match, found)
		}
	}

	wrongSizeTitles := append([]Title(nil), titles...)
	wrongSizeTitles[0].SizeBytes++
	if got := matchDiscRecord(record, map[string]bluRayPlaylist{}, streamFiles, wrongSizeTitles); len(got) != len(tests) {
		t.Fatalf("MakeMKV output-size difference rejected valid titles: identified %d, want %d", len(got), len(tests))
	}

	wrongSourceSizes := make(map[string]int64, len(streamFiles))
	for filename, size := range streamFiles {
		wrongSourceSizes[filename] = size
	}
	wrongSourceSizes["00635.m2ts"]++
	if got := matchDiscRecord(record, map[string]bluRayPlaylist{}, wrongSourceSizes, titles); len(got) != len(tests)-1 {
		t.Fatalf("mismatched source-file size was accepted: identified %d titles, want %d",
			len(got), len(tests)-1)
	}

	delete(streamFiles, "00635.m2ts")
	if got := matchDiscRecord(record, map[string]bluRayPlaylist{}, streamFiles, titles); len(got) != len(tests)-1 {
		t.Fatalf("missing source file was accepted: identified %d titles, want %d", len(got), len(tests)-1)
	}
}

func TestIdentifyBluRayTitleFallbackUsesStreamMetadata(t *testing.T) {
	tests := []struct {
		filename string
		title    string
		kind     string
		duration int64
		size     int64
	}{
		{"00635.m2ts", "Cleared For Take Off", "Extra", 555, 1001},
		{"00636.m2ts", "Breaking New Ground - Filming Top Gun: Maverick", "Extra", 476, 2002},
		{"00637.m2ts", "A Love Letter To Aviation", "Extra", 288, 3003},
		{"00638.m2ts", "Forging The Dark Star", "Extra", 451, 4004},
		{"00639.m2ts", `"Hold My hand" Lady Gaga Music Video`, "Music", 232, 5005},
		{"00640.m2ts", `"I Ain't Worried" Onerepublic Music Video`, "Music", 157, 6006},
	}
	responseBody := `{"data":{"mediaItems":{"nodes":[{"title":"Top Gun: Maverick","year":2022,"type":"movie","releases":[{"slug":"2022-blu-ray","title":"2022 Blu-Ray","discs":[{"name":"Blu-Ray","format":"Blu-ray","contentHash":"DIFFERENT","titles":[`
	for index, test := range tests {
		if index > 0 {
			responseBody += ","
		}
		responseBody += fmt.Sprintf(
			`{"sourceFile":%q,"segmentMap":%q,"duration":%q,"item":{"title":%q,"type":%q}}`,
			test.filename, strings.TrimSuffix(test.filename, ".m2ts"),
			fmt.Sprintf("%02d:%02d:%02d", test.duration/3600, test.duration/60%60, test.duration%60),
			test.title, test.kind,
		)
	}
	responseBody += `]}]}]}]}}}`
	identifier := &TheDiscDBIdentifier{Client: &http.Client{Transport: discDBRoundTripper(
		func(request *http.Request) (*http.Response, error) {
			var body struct {
				Variables map[string]string `json:"variables"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				return nil, err
			}
			payload := `{"data":{"mediaItems":{"nodes":[]}}}`
			if body.Variables["title"] != "" {
				payload = responseBody
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(payload)),
				Request:    request,
			}, nil
		},
	)}}

	bdmv := filepath.Join(t.TempDir(), "BDMV")
	streamDir := filepath.Join(bdmv, "STREAM")
	if err := os.MkdirAll(filepath.Join(bdmv, "PLAYLIST"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(streamDir, 0o700); err != nil {
		t.Fatal(err)
	}
	titles := make([]Title, 0, len(tests))
	for index, test := range tests {
		if err := os.WriteFile(filepath.Join(streamDir, test.filename),
			make([]byte, test.size), 0o600); err != nil {
			t.Fatal(err)
		}
		id := index + 1
		stagedFile := fmt.Sprintf("Top Gun- Maverick_t%02d.mkv", id)
		titles = append(titles, Title{
			ID: fmt.Sprint(id), Name: strings.TrimSuffix(stagedFile, ".mkv"),
			StagedFile: stagedFile, DurationSec: test.duration, SizeBytes: test.size,
		})
	}
	drive := Drive{ID: "E:", VolumeName: "TOP_GUN_MAVERICK"}
	result := ReadResult{MediaType: "bluray", VolumeName: "Top Gun: Maverick", Titles: titles}

	matches, err := identifier.identifyBluRay(context.Background(), drive, result, bdmv)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != len(tests) {
		t.Fatalf("identified %d titles, want %d: %+v", len(matches), len(tests), matches)
	}
	for index, test := range tests {
		key := strings.ToLower(fmt.Sprintf("Top Gun- Maverick_t%02d.mkv", index+1))
		match, found := matches[key]
		if !found || match.Title != test.title || match.ItemType != "extra" ||
			match.Confidence != "high" {
			t.Errorf("identification for %s = %+v, found=%t", test.filename, match, found)
		}
	}

	weakDrive := drive
	weakDrive.VolumeName = "TOP_GUN"
	weakResult := result
	weakResult.VolumeName = "TOP_GUN"
	if got, err := identifier.identifyBluRay(
		context.Background(), weakDrive, weakResult, bdmv,
	); err != nil {
		t.Fatal(err)
	} else if len(got) != 0 {
		t.Fatalf("weak title match assigned DiscDB entries: %+v", got)
	}
}

func TestParseDVDRecords(t *testing.T) {
	payload := json.RawMessage(`{
		"format":"DVD",
		"global_disc_id":"AABB",
		"content_hash":"CCDD",
		"media":{"title":"Example Series","year":2020,"type":"TV"},
		"release":{"title":"Season 1"},
		"disc":{"name":"Disc 2"},
		"titles":[
			{"source_file":"2","duration":"00:42:11","item":{"title":"Episode 4","type":"episode","season":1,"episode":4}}
		]
	}`)
	records, err := parseDVDRecords(payload, discIdentifier{Kind: "discid", Value: "AABB"})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Title != "Example Series" ||
		records[0].Titles[0].Duration != 2531 ||
		records[0].Titles[0].Item.Episode != 4 {
		t.Fatalf("parsed DVD records = %+v", records)
	}
}

func TestParseDiscDBDuration(t *testing.T) {
	for _, test := range []struct {
		input any
		want  float64
	}{
		{input: "01:02:03", want: 3723},
		{input: float64(42), want: 42},
		{input: json.Number("42.5"), want: 42.5},
	} {
		got, err := parseDiscDBDuration(test.input)
		if err != nil {
			t.Fatalf("parseDiscDBDuration(%v): %v", test.input, err)
		}
		if got != test.want {
			t.Errorf("parseDiscDBDuration(%v) = %v, want %v", test.input, got, test.want)
		}
	}
}

func TestDiscDBTitleLookupUsesDiscTitleAndFiltersFormat(t *testing.T) {
	requestTerms := make([]string, 0, 2)
	transport := discDBRoundTripper(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			Variables struct {
				Title string `json:"title"`
			} `json:"variables"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			return nil, err
		}
		requestTerms = append(requestTerms, payload.Variables.Title)
		responseBody := `{"data":{"mediaItems":{"nodes":[]}}}`
		if payload.Variables.Title == "Top Gun" {
			responseBody = `{"data":{"mediaItems":{"nodes":[
					{"title":"Top Gun: Maverick","year":2022,"type":"movie","releases":[
						{"slug":"top-gun-maverick","title":"Blu-ray release","discs":[
							{"name":"Disc 1","format":"Blu-ray","contentHash":"HASH","titles":[
								{"sourceFile":"00080.mpls","segmentMap":"00001","duration":"600","item":
									{"title":"Top Gun: Maverick","type":"movie","season":null,"episode":null}}
							]}
						]}
					]},
					{"title":"Top Gun: Maverick","year":2022,"type":"movie","releases":[
						{"slug":"top-gun-maverick-dvd","title":"DVD release","discs":[
							{"name":"Disc 1","format":"DVD","contentHash":"DVDHASH","titles":[]}
						]}
					]}
				]}}}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(responseBody)),
			Request:    request,
		}, nil
	})
	identifier := &TheDiscDBIdentifier{
		Client: &http.Client{Transport: transport},
	}
	records, err := identifier.lookupByTitle(context.Background(), "TOP_GUN_MAVERICK", "bluray")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(requestTerms, []string{"Top Gun", "Maverick"}) {
		t.Fatalf("TheDiscDB search terms = %v", requestTerms)
	}
	if len(records) != 1 || records[0].Format != "Blu-ray" {
		t.Fatalf("title lookup records = %+v", records)
	}
	identified := matchDiscRecordsByTitle(records, "TOP_GUN_MAVERICK", map[string]bluRayPlaylist{
		"00080.mpls": {
			File: "00080.mpls", Segments: []string{"00001"}, Duration: 600,
		},
	}, nil, []Title{{StagedFile: "title_t00.mkv", DurationSec: 600}})
	match, found := identified["title_t00.mkv"]
	if !found || match.ItemType != "movie" || match.Title != "Top Gun: Maverick" ||
		match.Year != 2022 || match.LookupVersion != theDiscDBLookupVersion {
		t.Fatalf("title-based identification = %+v, found=%t", match, found)
	}
}

func TestDiscDBTitleLookupRejectsWrongTitleAndMediaFormat(t *testing.T) {
	if !discTitlesMatch("TOP_GUN_MAVERICK", "Top Gun: Maverick") {
		t.Fatal("normalized optical title did not strongly match the DiscDB title")
	}
	if discTitlesMatch("TOP_GUN", "Top Gun: Maverick") {
		t.Fatal("partial optical title matched the DiscDB title too weakly")
	}
	if discTitlesMatch("TOP_GUN_MAVERICK", "Mission: Impossible") {
		t.Fatal("unrelated TheDiscDB media title matched the inserted disc title")
	}
	for _, test := range []struct {
		mediaType string
		format    string
		want      bool
	}{
		{"dvd", "DVD", true},
		{"dvd", "Blu-ray", false},
		{"bluray", "Ultra HD Blu-ray", true},
		{"bluray", "DVD", false},
	} {
		if got := discDBFormatMatches(test.mediaType, test.format); got != test.want {
			t.Errorf("discDBFormatMatches(%q, %q) = %t, want %t",
				test.mediaType, test.format, got, test.want)
		}
	}
}

func TestNormalizeDiscDBItemTypeAliases(t *testing.T) {
	for _, test := range []struct {
		itemKind  string
		mediaKind string
		season    int
		episode   int
		want      string
	}{
		{"MainMovie", "movie", 0, 0, "movie"},
		{"Featurette", "movie", 0, 0, "extra"},
		{"Music", "movie", 0, 0, "extra"},
		{"Episode", "tv", 2, 4, "episode"},
		{"Episode", "tv", 2, 0, ""},
	} {
		got := normalizeDiscItemType(discDBItem{
			Kind: test.itemKind, Season: test.season, Episode: test.episode,
		}, test.mediaKind)
		if got != test.want {
			t.Errorf("normalizeDiscItemType(%q, %q, %d, %d) = %q, want %q",
				test.itemKind, test.mediaKind, test.season, test.episode, got, test.want)
		}
	}
}

func TestNormalizeDiscExtraCategory(t *testing.T) {
	for _, test := range []struct {
		kind  string
		title string
		want  string
	}{
		{"MakingOf", "Making Of Feature", "behindthescenes"},
		{"Extra", "Breaking New Ground - Filming Top Gun", "behindthescenes"},
		{"Extra", "Official Trailer", "trailer"},
		{"DeletedScene", "Deleted Scene", "deleted"},
		{"Interview", "Cast Interview", "interview"},
		{"Music", "Lady Gaga Music Video", "other"},
		{"Featurette", "A Love Letter To Aviation", "featurette"},
		{"Extra", "Forging The Dark Star", "featurette"},
	} {
		got := normalizeDiscExtraCategory(discDBItem{Kind: test.kind}, test.title)
		if got != test.want {
			t.Errorf("normalizeDiscExtraCategory(%q, %q) = %q, want %q",
				test.kind, test.title, got, test.want)
		}
	}
}

func TestParseDiscDBSeasonAndEpisodeAsStrings(t *testing.T) {
	var raw discDBTitleJSON
	if err := json.Unmarshal([]byte(`{
			"sourceFile":"00080.mpls",
			"segmentMap":"00001",
			"duration":"00:42:11",
			"size":12345,
			"item":{"title":"Episode 4","type":"episode","season":"2","episode":"4"}
		}`), &raw); err != nil {
		t.Fatal(err)
	}
	title, err := normalizeDiscDBTitle(raw)
	if err != nil {
		t.Fatal(err)
	}
	if title.Item.Season != 2 || title.Item.Episode != 4 || title.SizeBytes != 12345 {
		t.Fatalf("GraphQL season/episode/size = %d/%d/%d, want 2/4/12345",
			title.Item.Season, title.Item.Episode, title.SizeBytes)
	}

	title, err = parseDVDTitle(json.RawMessage(`{
			"source_file":"4",
			"duration":"00:42:11",
			"item":{"title":"Episode 4","type":"episode","season":"2","episode":"4"}
		}`))
	if err != nil {
		t.Fatal(err)
	}
	if title.Item.Season != 2 || title.Item.Episode != 4 {
		t.Fatalf("DVD season/episode = %d/%d, want 2/4", title.Item.Season, title.Item.Episode)
	}
}

type discDBRoundTripper func(*http.Request) (*http.Response, error)

func (roundTripper discDBRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTripper(request)
}
