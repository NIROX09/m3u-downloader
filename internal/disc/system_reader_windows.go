//go:build windows

package disc

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

type systemReader struct{}

func NewSystemReader() Reader {
	return systemReader{}
}

func (systemReader) ListDrives(ctx context.Context) ([]Drive, error) {
	drivesBitMask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, fmt.Errorf("enumerate Windows drive letters: %w", err)
	}
	drives := make([]Drive, 0)
	for index := 0; index < 26; index++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		if drivesBitMask&(1<<index) == 0 {
			continue
		}
		letter := rune('A' + index)
		root := fmt.Sprintf("%c:\\", letter)
		rootPointer, err := windows.UTF16PtrFromString(root)
		if err != nil {
			return nil, fmt.Errorf("encode drive root %q: %w", root, err)
		}
		if windows.GetDriveType(rootPointer) != windows.DRIVE_CDROM {
			continue
		}

		volumeName := make([]uint16, 261)
		fileSystemName := make([]uint16, 32)
		var volumeSerial uint32
		err = windows.GetVolumeInformation(
			rootPointer,
			&volumeName[0],
			uint32(len(volumeName)),
			&volumeSerial,
			nil,
			nil,
			&fileSystemName[0],
			uint32(len(fileSystemName)),
		)
		drive := Drive{
			ID:   fmt.Sprintf("%c:", letter),
			Name: fmt.Sprintf("Optisches Laufwerk (%c:)", letter),
		}
		switch {
		case err == nil:
			drive.MediaPresent = true
			drive.VolumeName = windows.UTF16ToString(volumeName)
			drive.MediaID = fmt.Sprintf("%s:%08X:%s", drive.ID, volumeSerial, drive.VolumeName)
		case errors.Is(err, windows.ERROR_NOT_READY), errors.Is(err, windows.ERROR_NO_MEDIA_IN_DRIVE):
		default:
			return nil, fmt.Errorf("inspect optical drive %s: %w", drive.ID, err)
		}
		drives = append(drives, drive)
	}
	return drives, nil
}

func (systemReader) Inspect(context.Context, Drive) (ReadResult, error) {
	return ReadResult{}, ErrReadUnavailable
}

func (systemReader) Read(context.Context, Drive, string, ProgressFunc) (ReadResult, error) {
	return ReadResult{}, ErrReadUnavailable
}
