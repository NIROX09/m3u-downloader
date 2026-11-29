package disc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Thiritin/m3u-downloader/internal/store"
)

type Ingestor struct {
	Reader       Reader
	Store        *store.Store
	StagingDir   string
	MinFreeBytes uint64
	Space        func(string) (StorageSpace, error)
	readMu       sync.Mutex
}

const DefaultMinFreeBytes uint64 = 10 * 1024 * 1024 * 1024

// Ingest reads and atomically stages every title returned by the reader, then
// persists all staged titles as one queue operation.
func (i *Ingestor) Ingest(ctx context.Context, drive Drive, mode string, progress ProgressFunc) (ids []int64, err error) {
	if i.Reader == nil {
		return nil, ErrReaderUnavailable
	}
	if i.Store == nil {
		return nil, errors.New("disc job store is required")
	}
	if mode != "batch" && mode != "quick" {
		return nil, store.ErrInvalidDiscMode
	}
	i.readMu.Lock()
	defer i.readMu.Unlock()
	if strings.TrimSpace(i.StagingDir) == "" {
		return nil, errors.New("disc staging directory is required")
	}
	inspection, err := i.Reader.Inspect(ctx, drive)
	if err != nil {
		return nil, fmt.Errorf("inspect disc before reading: %w", err)
	}
	if err := ValidateMediaType(inspection.MediaType); err != nil {
		return nil, err
	}
	estimatedBytes, err := estimatedReadSize(inspection)
	if err != nil {
		return nil, err
	}
	minFreeBytes := i.MinFreeBytes
	if minFreeBytes == 0 {
		minFreeBytes = DefaultMinFreeBytes
	}
	space, err := i.stagingSpace()
	if err != nil {
		return nil, fmt.Errorf("check staging space before reading: %w", err)
	}
	if space.FreeBytes < estimatedBytes || space.FreeBytes-estimatedBytes < minFreeBytes {
		return nil, fmt.Errorf("%w: estimated %d bytes plus %d-byte reserve; %d bytes available",
			ErrInsufficientStagingSpace, estimatedBytes, minFreeBytes, space.FreeBytes)
	}
	root, err := filepath.Abs(i.StagingDir)
	if err != nil {
		return nil, fmt.Errorf("resolve staging directory: %w", err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("create staging directory: %w", err)
	}
	temporaryDir, err := os.MkdirTemp(root, ".reading-")
	if err != nil {
		return nil, fmt.Errorf("create temporary disc directory: %w", err)
	}
	published := false
	defer func() {
		if !published {
			if cleanupErr := os.RemoveAll(temporaryDir); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("remove incomplete staging directory: %w", cleanupErr))
			}
		}
	}()

	guardedProgress := func(bytesRead, totalBytes int64) error {
		if progress != nil {
			if err := progress(bytesRead, totalBytes); err != nil {
				return err
			}
		}
		currentSpace, err := i.stagingSpace()
		if err != nil {
			return fmt.Errorf("check staging space during read: %w", err)
		}
		if currentSpace.FreeBytes < minFreeBytes {
			return fmt.Errorf("%w: free space fell below the %d-byte reserve",
				ErrInsufficientStagingSpace, minFreeBytes)
		}
		return nil
	}
	result, err := i.Reader.Read(ctx, drive, temporaryDir, guardedProgress)
	if err != nil {
		return nil, fmt.Errorf("read disc: %w", err)
	}
	space, err = i.stagingSpace()
	if err != nil {
		return nil, fmt.Errorf("check staging space after read: %w", err)
	}
	if space.FreeBytes < minFreeBytes {
		return nil, fmt.Errorf("%w: free space fell below the %d-byte reserve",
			ErrInsufficientStagingSpace, minFreeBytes)
	}
	if err := ValidateMediaType(result.MediaType); err != nil {
		return nil, err
	}
	if len(result.Titles) == 0 {
		return nil, errors.New("reader returned no titles")
	}
	inputs, err := stagedJobs(result, temporaryDir, mode)
	if err != nil {
		return nil, err
	}
	stagingID := strings.TrimPrefix(filepath.Base(temporaryDir), ".reading-")
	finalDir := filepath.Join(root, "staged-"+stagingID)
	if err := os.Rename(temporaryDir, finalDir); err != nil {
		return nil, fmt.Errorf("publish staged disc: %w", err)
	}
	published = true
	for index := range inputs {
		relative, err := filepath.Rel(temporaryDir, inputs[index].SourcePath)
		if err != nil || relative == "." || filepath.IsAbs(relative) ||
			relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			cleanupErr := os.RemoveAll(finalDir)
			return nil, errors.Join(
				errors.New("reader returned a staged path outside the disc folder"),
				wrapCleanupError(cleanupErr, "remove invalid staged directory"),
			)
		}
		inputs[index].DiscKey = filepath.Base(finalDir)
		inputs[index].SourcePath = filepath.Join(finalDir, relative)
	}
	createdIDs, createErr := i.Store.CreateDiscJobs(ctx, inputs)
	if createErr != nil {
		cleanupErr := os.RemoveAll(finalDir)
		return nil, errors.Join(
			fmt.Errorf("persist staged disc titles: %w", createErr),
			wrapCleanupError(cleanupErr, "remove unqueued staged directory"),
		)
	}
	return createdIDs, nil
}

func (i *Ingestor) stagingSpace() (StorageSpace, error) {
	if i.Space != nil {
		return i.Space(i.StagingDir)
	}
	return StorageSpaceForPath(i.StagingDir)
}

func estimatedReadSize(result ReadResult) (uint64, error) {
	if len(result.Titles) == 0 {
		return 0, errors.New("reader inspection returned no titles")
	}
	var estimated uint64
	for _, title := range result.Titles {
		if title.SizeBytes <= 0 {
			return 0, fmt.Errorf("reader inspection is missing a positive size estimate for title %q", title.Name)
		}
		size := uint64(title.SizeBytes)
		if ^uint64(0)-estimated < size {
			return 0, errors.New("reader inspection size estimate overflow")
		}
		estimated += size
	}
	return estimated, nil
}

func wrapCleanupError(err error, operation string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func stagedJobs(result ReadResult, stagingDir, mode string) ([]store.NewDiscJob, error) {
	root, err := filepath.EvalSymlinks(stagingDir)
	if err != nil {
		return nil, fmt.Errorf("resolve temporary disc directory: %w", err)
	}
	jobs := make([]store.NewDiscJob, 0, len(result.Titles))
	seen := make(map[string]struct{}, len(result.Titles))
	for _, title := range result.Titles {
		if title.Kind != "movie" && title.Kind != "episode" &&
			title.Kind != "extra" && title.Kind != "unknown" {
			return nil, fmt.Errorf("reader returned unsupported title kind %q", title.Kind)
		}
		relative := filepath.Clean(title.StagedFile)
		if title.StagedFile == "" || filepath.IsAbs(relative) || relative == "." ||
			relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return nil, errors.New("reader returned an invalid staged filename")
		}
		if _, exists := seen[relative]; exists {
			return nil, fmt.Errorf("reader returned duplicate staged filename %q", relative)
		}
		seen[relative] = struct{}{}
		path := filepath.Join(stagingDir, relative)
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, fmt.Errorf("resolve staged title %q: %w", title.Name, err)
		}
		withinRoot, err := filepath.Rel(root, resolved)
		if err != nil || withinRoot == "." || filepath.IsAbs(withinRoot) ||
			withinRoot == ".." || strings.HasPrefix(withinRoot, ".."+string(filepath.Separator)) {
			return nil, errors.New("reader staged a title outside the temporary disc directory")
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, fmt.Errorf("stat staged title %q: %w", title.Name, err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, fmt.Errorf("staged title %q is empty or not a regular file", title.Name)
		}
		jobs = append(jobs, store.NewDiscJob{
			MediaType:  result.MediaType,
			Mode:       mode,
			ItemType:   title.Kind,
			Title:      title.Name,
			SourcePath: path,
			TotalBytes: info.Size(),
		})
	}
	return jobs, nil
}
