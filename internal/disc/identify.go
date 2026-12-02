package disc

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	theDiscDBGraphQLEndpoint = "https://thediscdb.com/graphql/"
	maxDiscMetadataBytes     = 32 << 20
	maxDiscDBResponseBytes   = 2 << 20
	theDiscDBLookupVersion   = 8
)

type Identification struct {
	ItemType           string   `json:"item_type"`
	Title              string   `json:"title"`
	DiscSourceFilename string   `json:"disc_source_filename,omitempty"`
	Year               int      `json:"year"`
	SeriesTitle        string   `json:"series_title"`
	ExtraScope         string   `json:"extra_scope"`
	ExtraCategory      string   `json:"extra_category,omitempty"`
	SeasonNumber       int      `json:"season_number"`
	EpisodeNumber      int      `json:"episode_number"`
	Confidence         string   `json:"confidence"`
	Methods            []string `json:"methods"`
	Evidence           []string `json:"evidence"`
	Warnings           []string `json:"warnings"`
	LookupVersion      int      `json:"lookup_version,omitempty"`
}

type Identifier interface {
	Identify(context.Context, Drive, ReadResult) (map[string]Identification, error)
}

type TheDiscDBIdentifier struct {
	Client *http.Client
}

type discDBRecord struct {
	Title       string
	Year        int
	Kind        string
	Release     string
	Disc        string
	Format      string
	ContentHash string
	Titles      []discDBTitle
	URL         string
}

type discDBTitle struct {
	SourceFile string
	Segments   []string
	Duration   float64
	SizeBytes  int64
	Item       discDBItem
}

type discDBTitleJSON struct {
	SourceFile string          `json:"sourceFile"`
	SegmentMap string          `json:"segmentMap"`
	Duration   json.RawMessage `json:"duration"`
	SizeBytes  int64           `json:"size"`
	Item       struct {
		Title   string          `json:"title"`
		Kind    string          `json:"type"`
		Season  json.RawMessage `json:"season"`
		Episode json.RawMessage `json:"episode"`
	} `json:"item"`
}

type discDBGraphQLResponse struct {
	Data struct {
		MediaItems struct {
			Nodes []struct {
				Title    string `json:"title"`
				Year     int    `json:"year"`
				Kind     string `json:"type"`
				Releases []struct {
					Slug  string `json:"slug"`
					Title string `json:"title"`
					Discs []struct {
						Name        string            `json:"name"`
						Format      string            `json:"format"`
						ContentHash string            `json:"contentHash"`
						Titles      []discDBTitleJSON `json:"titles"`
					} `json:"discs"`
				} `json:"releases"`
			} `json:"nodes"`
		} `json:"mediaItems"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type discDBItem struct {
	Title   string
	Kind    string
	Season  int
	Episode int
}

type bluRayPlaylist struct {
	File     string
	Segments []string
	Duration float64
}

func (i *TheDiscDBIdentifier) Identify(
	ctx context.Context,
	drive Drive,
	result ReadResult,
) (map[string]Identification, error) {
	root := strings.TrimRight(strings.TrimSpace(drive.ID), `\/`)
	if len(root) != 2 || root[1] != ':' {
		return nil, fmt.Errorf("unsupported optical drive path %q", drive.ID)
	}
	root += string(filepath.Separator)

	var discoveryErr error
	switch result.MediaType {
	case "dvd":
		videoTS := filepath.Join(root, "VIDEO_TS")
		identifiers, err := dvdDiscIdentifiers(videoTS)
		if err == nil {
			record, lookupErr := i.lookupDVD(ctx, identifiers)
			if lookupErr != nil && !errors.Is(lookupErr, errDiscDBNotFound) {
				return nil, lookupErr
			}
			if lookupErr == nil && record.Title != "" {
				matches := matchDiscRecord(record, nil, nil, result.Titles)
				if len(matches) > 0 {
					return matches, nil
				}
			}
		} else {
			discoveryErr = err
		}
	case "bluray":
		return i.identifyBluRay(ctx, drive, result, filepath.Join(root, "BDMV"))
	default:
		return nil, fmt.Errorf("TheDiscDB identification does not support media type %q", result.MediaType)
	}

	return i.identifyByTitle(ctx, drive, result, nil, nil, discoveryErr)
}

func (i *TheDiscDBIdentifier) identifyBluRay(
	ctx context.Context,
	drive Drive,
	result ReadResult,
	bdmv string,
) (map[string]Identification, error) {
	playlists, err := readBluRayPlaylists(filepath.Join(bdmv, "PLAYLIST"))
	if err != nil {
		return nil, err
	}
	hash, streamFiles, discoveryErr := bluRayContentHash(bdmv)
	if discoveryErr == nil {
		record, lookupErr := i.lookupBluRay(ctx, hash)
		if lookupErr != nil && !errors.Is(lookupErr, errDiscDBNotFound) {
			return nil, lookupErr
		}
		if lookupErr == nil && record.Title != "" {
			matches := matchDiscRecord(record, playlists, streamFiles, result.Titles)
			if len(matches) > 0 {
				return matches, nil
			}
		}
	}
	return i.identifyByTitle(ctx, drive, result, playlists, streamFiles, discoveryErr)
}

func (i *TheDiscDBIdentifier) identifyByTitle(
	ctx context.Context,
	drive Drive,
	result ReadResult,
	playlists map[string]bluRayPlaylist,
	streamFiles map[string]int64,
	discoveryErr error,
) (map[string]Identification, error) {
	candidates := discTitleCandidates(drive, result)
	if len(candidates) == 0 {
		if discoveryErr != nil {
			return nil, discoveryErr
		}
		return nil, nil
	}
	var lastErr error
	for _, title := range candidates {
		records, err := i.lookupByTitle(ctx, title, result.MediaType)
		if errors.Is(err, errDiscDBNotFound) {
			continue
		}
		if err != nil {
			lastErr = err
			break
		}
		matches := matchDiscRecordsByTitle(records, title, playlists, streamFiles, result.Titles)
		if len(matches) > 0 {
			return matches, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, nil
}

func (i *TheDiscDBIdentifier) lookupDVD(ctx context.Context, identifiers []discIdentifier) (discDBRecord, error) {
	var records []discDBRecord
	for _, identifier := range identifiers {
		if identifier.Value == "" {
			continue
		}
		var payload json.RawMessage
		err := i.getJSON(ctx, "https://thediscdb.com/api/"+identifier.Kind+"/"+identifier.Value, &payload)
		if errors.Is(err, errDiscDBNotFound) {
			continue
		}
		if err != nil {
			return discDBRecord{}, err
		}
		found, err := parseDVDRecords(payload, identifier)
		if err != nil {
			return discDBRecord{}, err
		}
		records = append(records, found...)
	}
	return selectUniqueDiscRecord(records)
}

func (i *TheDiscDBIdentifier) lookupBluRay(ctx context.Context, hash string) (discDBRecord, error) {
	const query = `query($hash: String) {
		mediaItems(where: { releases: { some: { discs: { some: { contentHash: { eq: $hash } } } } } }) {
			nodes { title year type releases { slug title discs(order: { index: ASC }) {
				index name format contentHash titles(order: { index: ASC }) {
					sourceFile segmentMap duration size item { title season episode type }
				}
			} } }
		}
	}`
	records, err := i.queryBluRayRecords(ctx, query, map[string]string{"hash": hash})
	if err != nil {
		return discDBRecord{}, err
	}
	var found []discDBRecord
	for _, record := range records {
		if strings.EqualFold(record.ContentHash, hash) {
			found = append(found, record)
		}
	}
	return selectUniqueDiscRecord(found)
}

func (i *TheDiscDBIdentifier) lookupByTitle(
	ctx context.Context,
	title string,
	mediaType string,
) ([]discDBRecord, error) {
	const query = `query($title: String!) {
		mediaItems(first: 25, where: { title: { contains: $title } }) {
			nodes { title year type releases { slug title discs(order: { index: ASC }) {
				name format contentHash titles(order: { index: ASC }) {
					sourceFile segmentMap duration size item { title season episode type }
				}
			} } }
		}
	}`
	var matchingFormat []discDBRecord
	for _, searchTerm := range discDBSearchTerms(title) {
		records, err := i.queryBluRayRecords(ctx, query, map[string]string{"title": searchTerm})
		if errors.Is(err, errDiscDBNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			if discDBFormatMatches(mediaType, record.Format) {
				matchingFormat = append(matchingFormat, record)
			}
		}
	}
	return matchingFormat, nil
}

func (i *TheDiscDBIdentifier) queryBluRayRecords(
	ctx context.Context,
	query string,
	variables map[string]string,
) ([]discDBRecord, error) {
	requestBody, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return nil, fmt.Errorf("encode TheDiscDB query: %w", err)
	}
	var response discDBGraphQLResponse
	if err := i.postJSON(ctx, theDiscDBGraphQLEndpoint, requestBody, &response); err != nil {
		return nil, err
	}
	if len(response.Errors) > 0 {
		return nil, fmt.Errorf("TheDiscDB lookup failed: %s", response.Errors[0].Message)
	}
	var records []discDBRecord
	for _, media := range response.Data.MediaItems.Nodes {
		for _, release := range media.Releases {
			releaseName := release.Title
			if releaseName == "" {
				releaseName = release.Slug
			}
			for _, entry := range release.Discs {
				titles := make([]discDBTitle, 0, len(entry.Titles))
				for _, rawTitle := range entry.Titles {
					title, err := normalizeDiscDBTitle(rawTitle)
					if err != nil {
						return nil, fmt.Errorf("decode TheDiscDB title: %w", err)
					}
					titles = append(titles, title)
				}
				records = append(records, discDBRecord{
					Title: media.Title, Year: media.Year, Kind: media.Kind,
					Release: releaseName, Disc: entry.Name, Format: entry.Format,
					ContentHash: entry.ContentHash, Titles: titles,
				})
			}
		}
	}
	return records, nil
}

type discIdentifier struct {
	Kind  string
	Value string
}

func dvdDiscIdentifiers(videoTS string) ([]discIdentifier, error) {
	entries, err := os.ReadDir(videoTS)
	if err != nil {
		return nil, fmt.Errorf("read DVD VIDEO_TS metadata: %w", err)
	}
	files := make([]os.DirEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			files = append(files, entry)
		}
	}
	sort.Slice(files, func(a, b int) bool {
		return strings.ToUpper(files[a].Name()) < strings.ToUpper(files[b].Name())
	})
	if len(files) == 0 {
		return nil, errors.New("DVD VIDEO_TS folder contains no metadata files")
	}
	contentHash := md5.New()
	for _, entry := range files {
		path := filepath.Join(videoTS, entry.Name())
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("inspect DVD metadata %q: %w", entry.Name(), err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.Size() < 0 {
			return nil, fmt.Errorf("DVD metadata %q has an invalid size", entry.Name())
		}
		var size [8]byte
		binary.LittleEndian.PutUint64(size[:], uint64(info.Size()))
		_, _ = contentHash.Write(size[:])
	}

	discID, err := dvdDiscID(videoTS)
	if err != nil {
		return nil, err
	}
	return []discIdentifier{
		{Kind: "discid", Value: discID},
		{Kind: "dischash", Value: strings.ToUpper(fmt.Sprintf("%x", contentHash.Sum(nil)))},
	}, nil
}

func dvdDiscID(videoTS string) (string, error) {
	vmg, err := readDiscMetadata(filepath.Join(videoTS, "VIDEO_TS.IFO"))
	if err != nil {
		return "", fmt.Errorf("read DVD VIDEO_TS.IFO: %w", err)
	}
	if len(vmg) < 64 || !bytes.HasPrefix(vmg, []byte("DVDVIDEO-VMG")) {
		return "", errors.New("DVD VIDEO_TS.IFO has an invalid VMG signature")
	}
	titleSetCount := int(binary.BigEndian.Uint16(vmg[62:64]))
	if titleSetCount < 1 || titleSetCount > 99 {
		return "", fmt.Errorf("DVD VIDEO_TS.IFO contains invalid title-set count %d", titleSetCount)
	}
	hash := md5.New()
	_, _ = hash.Write(vmg)
	for number := 1; number <= titleSetCount && number <= 9; number++ {
		path := filepath.Join(videoTS, fmt.Sprintf("VTS_%02d_0.IFO", number))
		data, err := readDiscMetadata(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read DVD title-set metadata %q: %w", filepath.Base(path), err)
		}
		_, _ = hash.Write(data)
	}
	return strings.ToUpper(fmt.Sprintf("%x", hash.Sum(nil))), nil
}

func readDiscMetadata(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > maxDiscMetadataBytes {
		return nil, fmt.Errorf("metadata file %q is not regular or exceeds %d bytes", path, maxDiscMetadataBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func bluRayContentHash(bdmv string) (string, map[string]int64, error) {
	streamDir := filepath.Join(bdmv, "STREAM")
	entries, err := os.ReadDir(streamDir)
	if err != nil {
		return "", nil, fmt.Errorf("read Blu-ray STREAM metadata: %w", err)
	}
	files := make([]os.DirEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".m2ts") {
			files = append(files, entry)
		}
	}
	sort.Slice(files, func(a, b int) bool { return files[a].Name() < files[b].Name() })
	if len(files) == 0 {
		return "", nil, errors.New("Blu-ray STREAM folder contains no M2TS files")
	}
	hash := md5.New()
	streamFiles := make(map[string]int64, len(files))
	for _, entry := range files {
		info, err := entry.Info()
		if err != nil {
			return "", nil, fmt.Errorf("inspect Blu-ray stream metadata %q: %w", entry.Name(), err)
		}
		if info.Size() < 0 {
			return "", nil, fmt.Errorf("Blu-ray stream metadata %q has an invalid size", entry.Name())
		}
		streamFiles[strings.ToLower(entry.Name())] = info.Size()
		var size [8]byte
		binary.LittleEndian.PutUint64(size[:], uint64(info.Size()))
		_, _ = hash.Write(size[:])
	}
	return strings.ToUpper(fmt.Sprintf("%x", hash.Sum(nil))), streamFiles, nil
}

func readBluRayPlaylists(directory string) (map[string]bluRayPlaylist, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("read Blu-ray playlist metadata: %w", err)
	}
	playlists := make(map[string]bluRayPlaylist)
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".mpls") {
			continue
		}
		path := filepath.Join(directory, entry.Name())
		data, err := readDiscMetadata(path)
		if err != nil {
			return nil, fmt.Errorf("read Blu-ray playlist %q: %w", entry.Name(), err)
		}
		playlist, err := parseBluRayPlaylist(entry.Name(), data)
		if err != nil {
			return nil, fmt.Errorf("parse Blu-ray playlist %q: %w", entry.Name(), err)
		}
		playlists[strings.ToLower(entry.Name())] = playlist
	}
	return playlists, nil
}

func parseBluRayPlaylist(filename string, data []byte) (bluRayPlaylist, error) {
	if len(data) < 20 || string(data[:4]) != "MPLS" {
		return bluRayPlaylist{}, errors.New("invalid MPLS signature or header")
	}
	start := int(binary.BigEndian.Uint32(data[8:12]))
	if start < 0 || start+10 > len(data) {
		return bluRayPlaylist{}, errors.New("MPLS playlist section is outside the file")
	}
	sectionLength := int(binary.BigEndian.Uint32(data[start : start+4]))
	end := start + 4 + sectionLength
	if sectionLength < 6 || end > len(data) {
		return bluRayPlaylist{}, errors.New("MPLS playlist section has an invalid length")
	}
	position := start + 4 + 2
	itemCount := int(binary.BigEndian.Uint16(data[position : position+2]))
	position += 4
	playlist := bluRayPlaylist{File: filename}
	for index := 0; index < itemCount; index++ {
		if position+2 > end {
			return bluRayPlaylist{}, fmt.Errorf("MPLS play item %d is truncated", index)
		}
		itemLength := int(binary.BigEndian.Uint16(data[position : position+2]))
		itemStart := position + 2
		itemEnd := itemStart + itemLength
		if itemLength < 20 || itemEnd > end || itemStart+20 > itemEnd {
			return bluRayPlaylist{}, fmt.Errorf("MPLS play item %d has an invalid length", index)
		}
		clip := strings.TrimSpace(string(data[itemStart : itemStart+5]))
		if len(clip) != 5 {
			return bluRayPlaylist{}, fmt.Errorf("MPLS play item %d has an invalid clip id", index)
		}
		timeOffset := itemStart + 12
		inTime := binary.BigEndian.Uint32(data[timeOffset : timeOffset+4])
		outTime := binary.BigEndian.Uint32(data[timeOffset+4 : timeOffset+8])
		if outTime < inTime {
			return bluRayPlaylist{}, fmt.Errorf("MPLS play item %d has a reversed time range", index)
		}
		playlist.Segments = append(playlist.Segments, clip)
		playlist.Duration += float64(outTime-inTime) / 45000
		position = itemEnd
	}
	if len(playlist.Segments) == 0 || playlist.Duration <= 0 {
		return bluRayPlaylist{}, errors.New("MPLS playlist contains no timed segments")
	}
	return playlist, nil
}

func normalizeDiscDBTitle(raw discDBTitleJSON) (discDBTitle, error) {
	var durationValue any
	if err := json.Unmarshal(raw.Duration, &durationValue); err != nil {
		return discDBTitle{}, fmt.Errorf("decode runtime: %w", err)
	}
	duration, err := parseDiscDBDuration(durationValue)
	if err != nil {
		return discDBTitle{}, err
	}
	season, err := parseDiscOrdinal(raw.Item.Season)
	if err != nil {
		return discDBTitle{}, fmt.Errorf("decode season: %w", err)
	}
	episode, err := parseDiscOrdinal(raw.Item.Episode)
	if err != nil {
		return discDBTitle{}, fmt.Errorf("decode episode: %w", err)
	}
	if raw.SizeBytes < 0 {
		return discDBTitle{}, errors.New("decode source size: size must not be negative")
	}
	var segments []string
	for _, segment := range strings.Split(raw.SegmentMap, ",") {
		segments = append(segments, normalizeSegment(segment))
	}
	return discDBTitle{
		SourceFile: strings.TrimSpace(raw.SourceFile),
		Segments:   segments,
		Duration:   duration,
		SizeBytes:  raw.SizeBytes,
		Item: discDBItem{
			Title:   strings.TrimSpace(raw.Item.Title),
			Kind:    strings.ToLower(strings.TrimSpace(raw.Item.Kind)),
			Season:  season,
			Episode: episode,
		},
	}, nil
}

func matchDiscRecord(
	record discDBRecord,
	playlists map[string]bluRayPlaylist,
	streamFiles map[string]int64,
	titles []Title,
) map[string]Identification {
	return matchDiscRecordWithEvidence(
		record, playlists, streamFiles, titles,
		[]string{"TheDiscDB disc fingerprint matched exactly."},
		[]string{"TheDiscDB", "MakeMKV runtime"},
	)
}

type discDBStructuralMatch struct {
	Title    discDBTitle
	Evidence string
}

func matchDiscRecordWithEvidence(
	record discDBRecord,
	playlists map[string]bluRayPlaylist,
	streamFiles map[string]int64,
	titles []Title,
	matchEvidence []string,
	methods []string,
) map[string]Identification {
	structurallyMatched := make([]discDBStructuralMatch, 0, len(record.Titles))
	for _, candidate := range record.Titles {
		structuralMatch := discDBStructuralMatch{Title: candidate}
		if playlists != nil {
			if strings.EqualFold(filepath.Ext(candidate.SourceFile), ".m2ts") {
				filename := strings.ToLower(filepath.Base(candidate.SourceFile))
				streamSize, ok := streamFiles[filename]
				segment := strings.TrimSuffix(filename, filepath.Ext(filename))
				if !ok || streamSize <= 0 ||
					!sameSegments(candidate.Segments, []string{segment}) {
					continue
				}
				if candidate.SizeBytes > 0 && streamSize != candidate.SizeBytes {
					continue
				}
				structuralMatch.Evidence =
					"TheDiscDB M2TS source file and segment match a stream file on the inserted disc."
				if candidate.SizeBytes > 0 {
					structuralMatch.Evidence += " The source file size also matches."
				}
			} else {
				playlist, ok := playlists[strings.ToLower(filepath.Base(candidate.SourceFile))]
				if !ok || !sameSegments(candidate.Segments, playlist.Segments) ||
					absFloat(candidate.Duration-playlist.Duration) > 2 {
					continue
				}
				structuralMatch.Evidence = "Blu-ray MPLS source file and segment sequence match."
			}
		}
		structurallyMatched = append(structurallyMatched, structuralMatch)
	}
	result := make(map[string]Identification)
	for _, structuralMatch := range structurallyMatched {
		databaseTitle := structuralMatch.Title
		if databaseTitle.Duration <= 0 {
			continue
		}
		var matches []Title
		for _, title := range titles {
			if title.DurationSec > 0 &&
				absFloat(float64(title.DurationSec)-databaseTitle.Duration) <= 1 {
				matches = append(matches, title)
			}
		}
		if len(matches) != 1 ||
			countTitlesAtDuration(structurallyMatched, databaseTitle.Duration) != 1 {
			continue
		}
		itemType := normalizeDiscItemType(databaseTitle.Item, record.Kind)
		if itemType == "" {
			continue
		}
		evidence := append([]string(nil), matchEvidence...)
		if structuralMatch.Evidence != "" {
			evidence = append(evidence, structuralMatch.Evidence)
		}
		evidence = append(evidence,
			"MakeMKV runtime uniquely matches the database title runtime.")
		title := databaseTitle.Item.Title
		if itemType == "movie" {
			title = record.Title
		}
		identification := Identification{
			ItemType: itemType, Title: title,
			DiscSourceFilename: filepath.Base(databaseTitle.SourceFile),
			Year:               record.Year, SeriesTitle: record.Title,
			SeasonNumber:  databaseTitle.Item.Season,
			EpisodeNumber: databaseTitle.Item.Episode, Confidence: "high",
			Methods:       append([]string(nil), methods...),
			Evidence:      evidence,
			LookupVersion: theDiscDBLookupVersion,
		}
		if itemType == "extra" {
			identification.ExtraScope = normalizeDiscMediaKind(record.Kind)
			identification.ExtraCategory = normalizeDiscExtraCategory(
				databaseTitle.Item, databaseTitle.Item.Title,
			)
		}
		if record.URL != "" {
			identification.Evidence = append(identification.Evidence,
				"TheDiscDB record: "+record.URL)
		}
		result[strings.ToLower(filepath.Base(matches[0].StagedFile))] = identification
	}
	return result
}

func matchDiscRecordsByTitle(
	records []discDBRecord,
	discTitle string,
	playlists map[string]bluRayPlaylist,
	streamFiles map[string]int64,
	titles []Title,
) map[string]Identification {
	matches := make(map[string]Identification)
	ambiguous := make(map[string]bool)
	for _, record := range records {
		if !discTitlesMatch(discTitle, record.Title) {
			continue
		}
		identified := matchDiscRecordWithEvidence(
			record, playlists, streamFiles, titles,
			[]string{
				"TheDiscDB media title matches the optical disc title.",
				"TheDiscDB release format matches the inserted disc type.",
			},
			[]string{"TheDiscDB title search", "TheDiscDB disc metadata", "MakeMKV runtime"},
		)
		for filename, identification := range identified {
			if ambiguous[filename] {
				continue
			}
			existing, found := matches[filename]
			if !found {
				matches[filename] = identification
				continue
			}
			if !sameDiscIdentification(existing, identification) {
				delete(matches, filename)
				ambiguous[filename] = true
			}
		}
	}
	return matches
}

func sameDiscIdentification(left, right Identification) bool {
	return left.ItemType == right.ItemType &&
		left.Title == right.Title &&
		left.DiscSourceFilename == right.DiscSourceFilename &&
		left.Year == right.Year &&
		left.SeriesTitle == right.SeriesTitle &&
		left.ExtraScope == right.ExtraScope &&
		left.ExtraCategory == right.ExtraCategory &&
		left.SeasonNumber == right.SeasonNumber &&
		left.EpisodeNumber == right.EpisodeNumber
}

func discTitleCandidates(drive Drive, result ReadResult) []string {
	candidates := make([]string, 0, 3)
	seen := make(map[string]bool)
	add := func(value string) {
		value = strings.TrimSpace(value)
		key := normalizeDiscTitle(value)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		candidates = append(candidates, value)
	}
	add(result.VolumeName)
	add(drive.VolumeName)

	titles := append([]Title(nil), result.Titles...)
	sort.SliceStable(titles, func(a, b int) bool {
		return titles[a].DurationSec > titles[b].DurationSec
	})
	for _, title := range titles {
		add(title.Name)
		if len(candidates) >= 3 {
			break
		}
	}
	return candidates
}

func discDBSearchTerms(title string) []string {
	tokens := strings.Fields(normalizeDiscTitle(title))
	if len(tokens) == 0 {
		return nil
	}
	terms := make([]string, 0, 2)
	add := func(value string) {
		if value == "" {
			return
		}
		for _, existing := range terms {
			if existing == value {
				return
			}
		}
		terms = append(terms, value)
	}
	if len(tokens) > 1 {
		add(titleCaseTokens(tokens[:2]))
	} else {
		add(titleCaseTokens(tokens))
	}
	longest := ""
	for _, token := range tokens {
		if len([]rune(token)) > len([]rune(longest)) {
			longest = token
		}
	}
	if len([]rune(longest)) >= 4 {
		add(titleCaseTokens([]string{longest}))
	}
	return terms
}

func titleCaseTokens(tokens []string) string {
	for index, token := range tokens {
		runes := []rune(token)
		if len(runes) == 0 {
			continue
		}
		runes[0] = unicode.ToUpper(runes[0])
		tokens[index] = string(runes)
	}
	return strings.Join(tokens, " ")
}

func normalizeDiscTitle(value string) string {
	var normalized strings.Builder
	for _, char := range strings.ToLower(strings.TrimSpace(value)) {
		if unicode.IsLetter(char) || unicode.IsNumber(char) {
			normalized.WriteRune(char)
		} else {
			normalized.WriteByte(' ')
		}
	}
	ignored := map[string]bool{
		"bdmv": true, "bd": true, "bluray": true, "blu": true, "ray": true,
		"disc": true, "disk": true, "dvd": true, "uhd": true, "4k": true,
		"edition": true, "extended": true, "theatrical": true, "unrated": true,
		"directors": true, "cut": true,
	}
	tokens := strings.Fields(normalized.String())
	filtered := tokens[:0]
	for _, token := range tokens {
		if ignored[token] || len([]rune(token)) == 1 && unicode.IsNumber([]rune(token)[0]) {
			continue
		}
		filtered = append(filtered, token)
	}
	return strings.Join(filtered, " ")
}

func discTitlesMatch(discTitle, databaseTitle string) bool {
	left := strings.Fields(normalizeDiscTitle(discTitle))
	right := strings.Fields(normalizeDiscTitle(databaseTitle))
	if len(left) == 0 || len(right) == 0 {
		return false
	}
	leftTokens := make(map[string]bool, len(left))
	for _, token := range left {
		leftTokens[token] = true
	}
	common := 0
	for _, token := range right {
		if leftTokens[token] {
			common++
		}
	}
	larger := len(left)
	if len(right) > larger {
		larger = len(right)
	}
	return float64(common)/float64(larger) >= 0.8
}

func discDBFormatMatches(mediaType, format string) bool {
	format = strings.ToLower(strings.TrimSpace(format))
	switch mediaType {
	case "dvd":
		return strings.Contains(format, "dvd")
	case "bluray":
		return strings.Contains(format, "blu-ray") ||
			strings.Contains(format, "bluray") ||
			strings.Contains(format, "uhd") ||
			strings.Contains(format, "4k")
	default:
		return false
	}
}

func normalizeDiscItemType(item discDBItem, mediaKind string) string {
	kind := strings.ToLower(strings.TrimSpace(item.Kind))
	switch kind {
	case "episode":
		if item.Season >= 0 && item.Episode > 0 {
			return "episode"
		}
	case "movie", "mainmovie", "film", "featurefilm":
		return "movie"
	case "extra", "bonus", "featurette", "trailer", "deletedscene", "makingof",
		"music", "musicvideo", "music video", "behindthescenes", "behind the scenes",
		"interview", "scene", "short", "deleted", "making of":
		if normalizeDiscMediaKind(mediaKind) == "" {
			return ""
		}
		return "extra"
	}
	return ""
}

func normalizeDiscExtraCategory(item discDBItem, title string) string {
	switch strings.ToLower(strings.TrimSpace(item.Kind)) {
	case "behindthescenes", "behind the scenes", "makingof", "making of":
		return "behindthescenes"
	case "deleted", "deletedscene", "deleted scene":
		return "deleted"
	case "featurette":
		return "featurette"
	case "interview":
		return "interview"
	case "scene":
		return "scene"
	case "short":
		return "short"
	case "trailer":
		return "trailer"
	case "music", "musicvideo", "music video":
		return "other"
	}

	name := strings.ToLower(strings.TrimSpace(title))
	switch {
	case strings.Contains(name, "trailer"):
		return "trailer"
	case strings.Contains(name, "deleted"):
		return "deleted"
	case strings.Contains(name, "interview"):
		return "interview"
	case strings.Contains(name, "music video"):
		return "other"
	case strings.Contains(name, "behind the scenes"),
		strings.Contains(name, "making of"),
		strings.Contains(name, "filming"):
		return "behindthescenes"
	case strings.Contains(name, "scene"):
		return "scene"
	case strings.Contains(name, "short"):
		return "short"
	default:
		return "featurette"
	}
}

func normalizeDiscMediaKind(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "movie", "film":
		return "movie"
	case "tv", "series", "show":
		return "series"
	default:
		return ""
	}
}

func countTitlesAtDuration(titles []discDBStructuralMatch, duration float64) int {
	count := 0
	for _, title := range titles {
		if absFloat(title.Title.Duration-duration) <= 1 {
			count++
		}
	}
	return count
}

func sameSegments(left, right []string) bool {
	if len(left) != len(right) || len(left) == 0 {
		return false
	}
	for index := range left {
		if normalizeSegment(left[index]) != normalizeSegment(right[index]) {
			return false
		}
	}
	return true
}

func normalizeSegment(value string) string {
	value = strings.TrimSpace(strings.TrimSuffix(strings.ToLower(value), ".m2ts"))
	if value == "" {
		return ""
	}
	if number, err := strconv.Atoi(value); err == nil {
		return fmt.Sprintf("%05d", number)
	}
	return value
}

func parseDiscDBDuration(value any) (float64, error) {
	switch typed := value.(type) {
	case string:
		parts := strings.Split(typed, ":")
		if len(parts) == 3 {
			hours, hourErr := strconv.ParseFloat(parts[0], 64)
			minutes, minuteErr := strconv.ParseFloat(parts[1], 64)
			seconds, secondErr := strconv.ParseFloat(parts[2], 64)
			if hourErr == nil && minuteErr == nil && secondErr == nil &&
				hours >= 0 && minutes >= 0 && minutes < 60 && seconds >= 0 && seconds < 60 {
				return hours*3600 + minutes*60 + seconds, nil
			}
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err == nil && value > 0 {
			return value, nil
		}
	case float64:
		if typed > 0 {
			return typed, nil
		}
	case json.Number:
		value, err := typed.Float64()
		if err == nil && value > 0 {
			return value, nil
		}
	}
	return 0, fmt.Errorf("invalid duration %v", value)
}

func parseDiscOrdinal(raw json.RawMessage) (int, error) {
	value := strings.TrimSpace(string(raw))
	if value == "" || value == "null" {
		return 0, nil
	}
	if strings.HasPrefix(value, `"`) {
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, err
		}
		value = strings.TrimSpace(value)
	}
	if value == "" {
		return 0, nil
	}
	if len(value) > 1 && (value[0] == 's' || value[0] == 'S' || value[0] == 'e' || value[0] == 'E') {
		value = value[1:]
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 0 {
		return 0, fmt.Errorf("invalid ordinal %q", value)
	}
	return number, nil
}

func absFloat(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

func selectUniqueDiscRecord(records []discDBRecord) (discDBRecord, error) {
	unique := make(map[string]discDBRecord)
	for _, record := range records {
		if strings.TrimSpace(record.Title) == "" {
			continue
		}
		keyData, err := json.Marshal(struct {
			Title   string
			Year    int
			Kind    string
			Release string
			Disc    string
			Titles  []discDBTitle
		}{
			Title: record.Title, Year: record.Year, Kind: record.Kind,
			Release: record.Release, Disc: record.Disc, Titles: record.Titles,
		})
		if err != nil {
			return discDBRecord{}, fmt.Errorf("compare TheDiscDB records: %w", err)
		}
		unique[string(keyData)] = record
	}
	if len(unique) == 0 {
		return discDBRecord{}, nil
	}
	if len(unique) > 1 {
		return discDBRecord{}, errors.New("TheDiscDB returned conflicting releases for this disc; automatic mapping withheld")
	}
	for _, record := range unique {
		return record, nil
	}
	return discDBRecord{}, nil
}

var errDiscDBNotFound = errors.New("TheDiscDB record not found")

func (i *TheDiscDBIdentifier) getJSON(
	ctx context.Context,
	url string,
	target any,
) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("create TheDiscDB request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "PlexMediaManager/1.0")
	return i.sendJSON(request, target)
}

func (i *TheDiscDBIdentifier) postJSON(
	ctx context.Context,
	url string,
	body []byte,
	target any,
) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create TheDiscDB request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", "PlexMediaManager/1.0")
	return i.sendJSON(request, target)
}

func (i *TheDiscDBIdentifier) sendJSON(request *http.Request, target any) error {
	client := i.Client
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("query TheDiscDB: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return errDiscDBNotFound
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("TheDiscDB returned HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxDiscDBResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read TheDiscDB response: %w", err)
	}
	if len(data) > maxDiscDBResponseBytes {
		return fmt.Errorf("TheDiscDB response exceeds %d bytes", maxDiscDBResponseBytes)
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("decode TheDiscDB response: %w", err)
	}
	return nil
}

func parseDVDRecords(payload json.RawMessage, identifier discIdentifier) ([]discDBRecord, error) {
	type dvdRecord struct {
		Format       string `json:"format"`
		GlobalDiscID string `json:"global_disc_id"`
		ContentHash  string `json:"content_hash"`
		Media        struct {
			Title string `json:"title"`
			Year  int    `json:"year"`
			Kind  string `json:"type"`
		} `json:"media"`
		Release struct {
			Title string `json:"title"`
		} `json:"release"`
		Disc struct {
			Name string `json:"name"`
		} `json:"disc"`
		Titles []json.RawMessage `json:"titles"`
	}
	var encodedRecords []json.RawMessage
	if len(payload) > 0 && payload[0] == '{' {
		encodedRecords = []json.RawMessage{payload}
	} else if err := json.Unmarshal(payload, &encodedRecords); err != nil {
		return nil, fmt.Errorf("decode TheDiscDB DVD records: %w", err)
	}
	var records []discDBRecord
	for _, encodedRecord := range encodedRecords {
		var raw dvdRecord
		if err := json.Unmarshal(encodedRecord, &raw); err != nil {
			return nil, fmt.Errorf("decode TheDiscDB DVD record: %w", err)
		}
		if !strings.EqualFold(raw.Format, "DVD") {
			continue
		}
		if identifier.Kind == "discid" && !strings.EqualFold(raw.GlobalDiscID, identifier.Value) {
			continue
		}
		if identifier.Kind == "dischash" && !strings.EqualFold(raw.ContentHash, identifier.Value) {
			continue
		}
		record := discDBRecord{
			Title: raw.Media.Title, Year: raw.Media.Year, Kind: raw.Media.Kind,
			Release: raw.Release.Title, Disc: raw.Disc.Name,
			URL: "https://thediscdb.com/api/" + identifier.Kind + "/" + identifier.Value,
		}
		for _, rawTitle := range raw.Titles {
			title, err := parseDVDTitle(rawTitle)
			if err != nil {
				return nil, err
			}
			record.Titles = append(record.Titles, title)
		}
		records = append(records, record)
	}
	return records, nil
}

func parseDVDTitle(data json.RawMessage) (discDBTitle, error) {
	var raw struct {
		SourceFile string          `json:"source_file"`
		SegmentMap string          `json:"segment_map"`
		Duration   json.RawMessage `json:"duration"`
		Item       struct {
			Title   string          `json:"title"`
			Kind    string          `json:"type"`
			Season  json.RawMessage `json:"season"`
			Episode json.RawMessage `json:"episode"`
		} `json:"item"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return discDBTitle{}, fmt.Errorf("decode TheDiscDB DVD title: %w", err)
	}
	var duration any
	if err := json.Unmarshal(raw.Duration, &duration); err != nil {
		return discDBTitle{}, fmt.Errorf("decode TheDiscDB DVD title duration: %w", err)
	}
	if number, ok := duration.(float64); ok {
		duration = json.Number(strconv.FormatFloat(number, 'f', -1, 64))
	}
	seconds, err := parseDiscDBDuration(duration)
	if err != nil {
		return discDBTitle{}, err
	}
	season, err := parseDiscOrdinal(raw.Item.Season)
	if err != nil {
		return discDBTitle{}, fmt.Errorf("decode TheDiscDB DVD title season: %w", err)
	}
	episode, err := parseDiscOrdinal(raw.Item.Episode)
	if err != nil {
		return discDBTitle{}, fmt.Errorf("decode TheDiscDB DVD title episode: %w", err)
	}
	return discDBTitle{
		SourceFile: strings.TrimSpace(raw.SourceFile),
		Segments:   strings.Split(raw.SegmentMap, ","),
		Duration:   seconds,
		Item: discDBItem{
			Title: raw.Item.Title, Kind: strings.ToLower(strings.TrimSpace(raw.Item.Kind)),
			Season: season, Episode: episode,
		},
	}, nil
}
