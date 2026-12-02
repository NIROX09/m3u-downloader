package disc

import (
	"context"
	"errors"
	"fmt"
)

var ErrReaderUnavailable = errors.New("disc reader is not configured")
var ErrReadUnavailable = errors.New("disc title reading is not implemented")
var ErrInsufficientStagingSpace = errors.New("insufficient staging disk space")
var ErrDiscAlreadyStaged = errors.New("disc is already present in the processing queue")

type Drive struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MediaPresent bool   `json:"media_present"`
	VolumeName   string `json:"volume_name"`
	MediaID      string `json:"-"`
}

type Title struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DurationSec int64  `json:"duration_seconds"`
	SizeBytes   int64  `json:"size_bytes"`
	Kind        string `json:"kind"`
	StagedFile  string `json:"staged_file"`
}

type ReadResult struct {
	MediaType  string  `json:"media_type"`
	VolumeName string  `json:"volume_name"`
	Titles     []Title `json:"titles"`
}

type ProgressFunc func(bytesRead, totalBytes int64) error

// Reader is the hardware boundary. Inspect must provide a positive upper-bound
// size estimate for every title before Read. Read implementations must not
// report a title complete until its staged output is closed and validated, and
// must stop when the context is cancelled or the progress callback returns an
// error.
type Reader interface {
	ListDrives(context.Context) ([]Drive, error)
	Inspect(context.Context, Drive) (ReadResult, error)
	Read(context.Context, Drive, string, ProgressFunc) (ReadResult, error)
}

type SelectedTitleReader interface {
	ReadSelected(context.Context, Drive, string, ProgressFunc, []string) (ReadResult, error)
}

type UnavailableReader struct{}

func (UnavailableReader) ListDrives(context.Context) ([]Drive, error) {
	return nil, ErrReaderUnavailable
}

func (UnavailableReader) Inspect(context.Context, Drive) (ReadResult, error) {
	return ReadResult{}, ErrReaderUnavailable
}

func (UnavailableReader) Read(context.Context, Drive, string, ProgressFunc) (ReadResult, error) {
	return ReadResult{}, ErrReaderUnavailable
}

func ValidateMediaType(value string) error {
	switch value {
	case "dvd", "bluray", "unknown":
		return nil
	default:
		return fmt.Errorf("unsupported media type %q", value)
	}
}
