package disc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/store"
)

const DiscManifestFilename = "disc-manifest.json"
const maxDiscManifestSize = 4 << 20

var discManifestMu sync.Mutex

type DiscManifest struct {
	Version    int                `json:"version"`
	DiscKey    string             `json:"disc_key"`
	DriveID    string             `json:"drive_id"`
	MediaType  string             `json:"media_type"`
	VolumeName string             `json:"volume_name"`
	ReadAt     time.Time          `json:"read_at"`
	Metadata   ReadResult         `json:"metadata"`
	Files      []DiscManifestFile `json:"files"`
}

type DiscManifestFile struct {
	TitleID            string               `json:"title_id"`
	OriginalFilename   string               `json:"original_filename"`
	OriginalTitle      string               `json:"original_title"`
	DiscSourceFilename string               `json:"disc_source_filename,omitempty"`
	StagedFilename     string               `json:"staged_filename"`
	SizeBytes          int64                `json:"size_bytes"`
	CurrentLocation    string               `json:"current_location"`
	DestinationPath    string               `json:"destination_path,omitempty"`
	TransferStatus     string               `json:"transfer_status"`
	TransferredAt      time.Time            `json:"transferred_at,omitempty"`
	Recognition        json.RawMessage      `json:"recognition,omitempty"`
	Mapping            store.DiscJobMapping `json:"mapping"`
}

type DiscManifestMappingUpdate struct {
	CurrentLocation string
	Mapping         store.DiscJobMapping
	Reassigning     bool
}

func ReadDiscManifest(path string) (DiscManifest, error) {
	discManifestMu.Lock()
	defer discManifestMu.Unlock()
	return readDiscManifest(path)
}

func readDiscManifest(path string) (DiscManifest, error) {
	file, err := os.Open(path)
	if err != nil {
		return DiscManifest{}, err
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxDiscManifestSize+1))
	if err != nil {
		return DiscManifest{}, fmt.Errorf("read disc manifest: %w", err)
	}
	if len(data) > maxDiscManifestSize {
		return DiscManifest{}, errors.New("disc manifest exceeds the 4 MiB limit")
	}
	var manifest DiscManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return DiscManifest{}, fmt.Errorf("decode disc manifest: %w", err)
	}
	if manifest.Version != 1 || strings.TrimSpace(manifest.DiscKey) == "" || len(manifest.Files) == 0 {
		return DiscManifest{}, errors.New("disc manifest is incomplete or has an unsupported version")
	}
	return manifest, nil
}

func WriteDiscManifest(path string, manifest DiscManifest) error {
	discManifestMu.Lock()
	defer discManifestMu.Unlock()
	return writeDiscManifest(path, manifest)
}

func writeDiscManifest(path string, manifest DiscManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode disc manifest: %w", err)
	}
	if len(data) > maxDiscManifestSize {
		return errors.New("disc manifest exceeds the 4 MiB limit")
	}
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".disc-manifest-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary disc manifest: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("secure temporary disc manifest: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write disc manifest: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync disc manifest: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close disc manifest: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("publish disc manifest: %w", err)
	}
	return nil
}

func UpdateTransferredDiscManifest(
	path string,
	currentLocation string,
	destinationPath string,
	mapping store.DiscJobMapping,
) error {
	discManifestMu.Lock()
	defer discManifestMu.Unlock()
	manifest, err := readDiscManifest(path)
	if err != nil {
		return err
	}
	index := manifestFileIndex(manifest.Files, currentLocation)
	if index < 0 {
		return fmt.Errorf("disc manifest has no file at current location %q", currentLocation)
	}
	manifest.Files[index].CurrentLocation = destinationPath
	manifest.Files[index].DestinationPath = destinationPath
	manifest.Files[index].TransferStatus = "transferred"
	manifest.Files[index].TransferredAt = time.Now().UTC()
	manifest.Files[index].Mapping = mapping
	return writeDiscManifest(path, manifest)
}

func UpdateDiscManifestMappings(path string, updates []DiscManifestMappingUpdate) error {
	discManifestMu.Lock()
	defer discManifestMu.Unlock()
	manifest, err := readDiscManifest(path)
	if err != nil {
		return err
	}
	for _, update := range updates {
		index := manifestFileIndex(manifest.Files, update.CurrentLocation)
		if index < 0 {
			return fmt.Errorf("disc manifest has no file at current location %q", update.CurrentLocation)
		}
		file := &manifest.Files[index]
		file.Mapping = update.Mapping
		file.DestinationPath = update.Mapping.DestPath
		if update.Reassigning {
			file.TransferStatus = "reassigning"
		}
	}
	return writeDiscManifest(path, manifest)
}

func manifestFileIndex(files []DiscManifestFile, location string) int {
	for index := range files {
		if sameDiscPath(files[index].CurrentLocation, location) {
			return index
		}
	}
	return -1
}

func sameDiscPath(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	leftAbs, leftErr := filepath.Abs(filepath.Clean(left))
	rightAbs, rightErr := filepath.Abs(filepath.Clean(right))
	return leftErr == nil && rightErr == nil && strings.EqualFold(leftAbs, rightAbs)
}

func discMappingFromJob(job store.DiscJobRow) store.DiscJobMapping {
	return store.DiscJobMapping{
		ItemType: job.ItemType, Title: job.Title, ParentTitle: job.ParentTitle,
		ExtraScope: job.ExtraScope, ExtraCategory: job.ExtraCategory, Year: job.Year,
		SeriesTitle: job.SeriesTitle, SeasonNumber: job.SeasonNumber,
		EpisodeNumber: job.EpisodeNumber, DestPath: job.DestPath, Excluded: job.Excluded,
	}
}

func encodeManifestRecognition(raw string) json.RawMessage {
	if len(raw) == 0 || !json.Valid([]byte(raw)) {
		return nil
	}
	return append(json.RawMessage(nil), []byte(raw)...)
}
