//go:build !windows

package disc

import (
	"golang.org/x/sys/unix"
)

func storageSpaceAt(path string) (StorageSpace, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return StorageSpace{}, err
	}
	return StorageSpace{
		FreeBytes:  uint64(stat.Bavail) * uint64(stat.Bsize),
		TotalBytes: uint64(stat.Blocks) * uint64(stat.Bsize),
	}, nil
}
