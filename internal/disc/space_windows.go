//go:build windows

package disc

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func storageSpaceAt(path string) (StorageSpace, error) {
	directory, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return StorageSpace{}, fmt.Errorf("encode staging path: %w", err)
	}
	var available, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(directory, &available, &total, &free); err != nil {
		return StorageSpace{}, err
	}
	return StorageSpace{FreeBytes: available, TotalBytes: total}, nil
}
