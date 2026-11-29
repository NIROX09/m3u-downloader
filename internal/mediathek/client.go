package mediathek

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultEndpoint  = "https://mediathekviewweb.de/api/query"
	maxResponseBytes = 32 << 20
)

type Client struct {
	endpoint   string
	httpClient *http.Client
}

func NewClient(endpoint string, httpClient *http.Client) (*Client, error) {
	if strings.TrimSpace(endpoint) == "" {
		endpoint = DefaultEndpoint
	}
	parsed, err := url.ParseRequestURI(endpoint)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, fmt.Errorf("invalid MediathekViewWeb endpoint %q", endpoint)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{endpoint: parsed.String(), httpClient: httpClient}, nil
}

func (c *Client) Search(ctx context.Context, query SearchQuery) (*SearchResponse, error) {
	if err := query.Validate(); err != nil {
		return nil, err
	}
	body, err := json.Marshal(query)
	if err != nil {
		return nil, fmt.Errorf("encode MediathekViewWeb query: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create MediathekViewWeb request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("MediathekViewWeb query: %w", err)
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read MediathekViewWeb response: %w", err)
	}
	if len(responseBody) > maxResponseBytes {
		return nil, fmt.Errorf("MediathekViewWeb response exceeds %d bytes", maxResponseBytes)
	}

	var envelope apiEnvelope
	if err := json.Unmarshal(responseBody, &envelope); err != nil {
		return nil, fmt.Errorf("decode MediathekViewWeb response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices || len(envelope.Errors) > 0 {
		return nil, &APIError{StatusCode: resp.StatusCode, Messages: envelope.Errors}
	}
	if envelope.Result == nil {
		return nil, fmt.Errorf("MediathekViewWeb response has no result")
	}

	out := &SearchResponse{QueryInfo: envelope.Result.QueryInfo}
	out.Results = make([]Item, 0, len(envelope.Result.Results))
	for _, raw := range envelope.Result.Results {
		var entry SearchEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, fmt.Errorf("decode MediathekViewWeb result: %w", err)
		}
		out.Results = append(out.Results, MapEntry(entry, raw))
	}
	return out, nil
}

type apiEnvelope struct {
	Result *struct {
		Results   []json.RawMessage `json:"results"`
		QueryInfo QueryInfo         `json:"queryInfo"`
	} `json:"result"`
	Errors []string `json:"err"`
}
