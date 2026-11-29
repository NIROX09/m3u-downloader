package disc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type StorageSpace struct {
	FreeBytes  uint64 `json:"free_bytes"`
	TotalBytes uint64 `json:"total_bytes"`
}

func StorageSpaceForPath(path string) (StorageSpace, error) {
	if strings.TrimSpace(path) == "" {
		return StorageSpace{}, errors.New("staging directory is required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return StorageSpace{}, fmt.Errorf("resolve staging directory: %w", err)
	}
	for {
		info, statErr := os.Stat(absolute)
		if statErr == nil {
			if !info.IsDir() {
				return StorageSpace{}, errors.New("staging path is not a directory")
			}
			break
		}
		if !errors.Is(statErr, os.ErrNotExist) {
			return StorageSpace{}, fmt.Errorf("inspect staging path: %w", statErr)
		}
		parent := filepath.Dir(absolute)
		if parent == absolute {
			return StorageSpace{}, fmt.Errorf("find existing staging volume: %w", statErr)
		}
		absolute = parent
	}
	space, err := storageSpaceAt(absolute)
	if err != nil {
		return StorageSpace{}, fmt.Errorf("inspect staging volume: %w", err)
	}
	return space, nil
}
