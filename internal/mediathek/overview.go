package mediathek

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxOverviewBytes = 4 << 20

type SeriesOverview struct {
	URL         string `json:"url"`
	Description string `json:"description"`
	Thumbnail   string `json:"thumbnail_url"`
}

var (
	htmlTagPattern         = regexp.MustCompile(`(?is)<(?:meta|link)\b[^>]*>`)
	htmlAttributePattern   = regexp.MustCompile(`(?i)([a-zA-Z_:][-a-zA-Z0-9_:]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	sendereiheLinkPattern  = regexp.MustCompile(`(?i)href\s*=\s*["']([^"']*/sendereihe/[^"']+)["']`)
	imageDimensionsPattern = regexp.MustCompile(`~(\d+)x(\d+)`)
)

func LoadSeriesOverview(ctx context.Context, websiteURL, topic string) (SeriesOverview, error) {
	episodeURL, err := parseOfficialPageURL(websiteURL)
	if err != nil {
		return SeriesOverview{}, err
	}

	client := &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many overview redirects")
			}
			if _, err := parseOfficialPageURL(request.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}

	overviewURL, deriveErr := deriveZDFOverviewURL(episodeURL)
	var episodeHTML []byte
	if deriveErr != nil || overviewURL == nil {
		var finalURL *url.URL
		episodeHTML, finalURL, err = fetchOverviewPage(ctx, client, episodeURL)
		if err != nil {
			return SeriesOverview{}, err
		}
		episodeURL = finalURL
		overviewURL = findORFOverviewURL(episodeURL, episodeHTML, topic)
		if overviewURL == nil {
			overviewURL = episodeURL
		}
	}

	pageHTML := episodeHTML
	finalURL := overviewURL
	if overviewURL.String() != episodeURL.String() {
		pageHTML, finalURL, err = fetchOverviewPage(ctx, client, overviewURL)
		if err != nil {
			return SeriesOverview{}, err
		}
	}
	metadata := extractPageMetadata(finalURL, pageHTML)
	if metadata.Description == "" && len(episodeHTML) > 0 {
		metadata.Description = extractPageMetadata(episodeURL, episodeHTML).Description
	}
	if metadata.Thumbnail == "" {
		return metadata, fmt.Errorf("series overview has no thumbnail")
	}
	return metadata, nil
}

func parseOfficialPageURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" ||
		parsed.User != nil || (parsed.Port() != "" && parsed.Port() != "443") ||
		!isOfficialMediathekHost(parsed.Hostname()) {
		return nil, fmt.Errorf("unsupported Mediathek website URL")
	}
	return parsed, nil
}

func isOfficialMediathekHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, domain := range []string{"zdf.de", "orf.at", "ardmediathek.de", "ard.de"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func deriveZDFOverviewURL(episodeURL *url.URL) (*url.URL, error) {
	if !strings.HasSuffix(strings.ToLower(episodeURL.Hostname()), "zdf.de") {
		return nil, fmt.Errorf("not a ZDF page")
	}
	segments := strings.Split(strings.Trim(episodeURL.Path, "/"), "/")
	if len(segments) < 4 || segments[0] != "video" || segments[1] != "serien" {
		return nil, fmt.Errorf("ZDF series page could not be derived")
	}
	overview := *episodeURL
	overview.Path = "/serien/" + segments[2]
	overview.RawQuery = ""
	overview.Fragment = ""
	return &overview, nil
}

func findORFOverviewURL(pageURL *url.URL, page []byte, topic string) *url.URL {
	if !strings.HasSuffix(strings.ToLower(pageURL.Hostname()), "orf.at") {
		return nil
	}
	text := string(page)
	var first *url.URL
	slug := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(topic), " ", "-"))
	for _, match := range sendereiheLinkPattern.FindAllStringSubmatch(text, -1) {
		reference, err := url.Parse(html.UnescapeString(match[1]))
		if err != nil {
			continue
		}
		candidate := pageURL.ResolveReference(reference)
		if _, err := parseOfficialPageURL(candidate.String()); err != nil {
			continue
		}
		if first == nil {
			first = candidate
		}
		if slug != "" && strings.Contains(strings.ToLower(candidate.Path), slug) {
			return candidate
		}
	}
	return first
}

func fetchOverviewPage(ctx context.Context, client *http.Client, pageURL *url.URL) ([]byte, *url.URL, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL.String(), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("create series overview request: %w", err)
	}
	request.Header.Set("Accept", "text/html")
	request.Header.Set("User-Agent", "PlexMediaManager/1.0")
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch series overview: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, nil, fmt.Errorf("series overview returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxOverviewBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read series overview: %w", err)
	}
	if len(body) > maxOverviewBytes {
		return nil, nil, fmt.Errorf("series overview exceeds %d bytes", maxOverviewBytes)
	}
	if response.Request == nil || response.Request.URL == nil {
		return nil, nil, fmt.Errorf("series overview response URL is missing")
	}
	return body, response.Request.URL, nil
}

func extractPageMetadata(pageURL *url.URL, page []byte) SeriesOverview {
	metadata := SeriesOverview{URL: pageURL.String()}
	var candidates []imageCandidate
	for _, tag := range htmlTagPattern.FindAll(page, -1) {
		attributes := make(map[string]string)
		for _, match := range htmlAttributePattern.FindAllSubmatch(tag, -1) {
			value := match[2]
			if value == nil {
				value = match[3]
			}
			if value == nil {
				value = match[4]
			}
			attributes[strings.ToLower(string(match[1]))] = html.UnescapeString(string(value))
		}

		name := strings.ToLower(attributes["name"])
		property := strings.ToLower(attributes["property"])
		if (name == "description" || property == "og:description") && metadata.Description == "" {
			metadata.Description = strings.TrimSpace(attributes["content"])
		}
		if (property == "og:image" || name == "twitter:image") && attributes["content"] != "" {
			candidates = append(candidates, makeImageCandidate(pageURL, attributes["content"], 0, 0, true))
		}
		if strings.EqualFold(attributes["as"], "image") {
			if srcSet := attributes["imagesrcset"]; srcSet != "" {
				candidates = append(candidates, parseImageCandidates(pageURL, srcSet)...)
			} else if attributes["href"] != "" {
				candidates = append(candidates,
					makeImageCandidate(pageURL, attributes["href"], 0, 0, false))
			}
		}
	}
	if len(candidates) == 0 {
		return metadata
	}
	best := candidates[0]
	for _, candidate := range candidates[1:] {
		if candidate.score > best.score {
			best = candidate
		}
	}
	metadata.Thumbnail = best.url
	return metadata
}

type imageCandidate struct {
	url   string
	score int
}

func parseImageCandidates(pageURL *url.URL, srcSet string) []imageCandidate {
	var candidates []imageCandidate
	for _, entry := range strings.Split(srcSet, ",") {
		fields := strings.Fields(strings.TrimSpace(entry))
		if len(fields) == 0 {
			continue
		}
		width, height := 0, 0
		if dimensions := imageDimensionsPattern.FindStringSubmatch(fields[0]); len(dimensions) == 3 {
			width, _ = strconv.Atoi(dimensions[1])
			height, _ = strconv.Atoi(dimensions[2])
		}
		candidates = append(candidates,
			makeImageCandidate(pageURL, fields[0], width, height, false))
	}
	return candidates
}

func makeImageCandidate(pageURL *url.URL, raw string, width, height int, openGraph bool) imageCandidate {
	reference, err := url.Parse(html.UnescapeString(strings.TrimSpace(raw)))
	if err != nil {
		return imageCandidate{}
	}
	imageURL := pageURL.ResolveReference(reference)
	if imageURL.Scheme != "https" || imageURL.Hostname() == "" {
		return imageCandidate{}
	}
	score := width
	if height > 0 && float64(width)/float64(height) < 1.15 {
		score += 100000
	}
	if openGraph {
		score += 1
	}
	return imageCandidate{url: imageURL.String(), score: score}
}
