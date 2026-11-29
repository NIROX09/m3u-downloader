package mediathek

import (
	"fmt"
	"strings"
)

type APIError struct {
	StatusCode int
	Messages   []string
}

func (e *APIError) Error() string {
	message := strings.Join(e.Messages, "; ")
	if message == "" {
		message = httpStatusText(e.StatusCode)
	}
	return fmt.Sprintf("MediathekViewWeb API returned HTTP %d: %s", e.StatusCode, message)
}

func httpStatusText(status int) string {
	if status == 0 {
		return "unspecified API error"
	}
	return fmt.Sprintf("request failed with status %d", status)
}
