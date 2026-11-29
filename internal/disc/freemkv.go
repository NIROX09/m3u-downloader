package disc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	defaultFreeMKVTimeout = 6 * time.Hour
	maxFreeMKVOutput      = 16 * 1024
)

// FreeMKVFileProcessor remuxes a local media file using FreeMKV's file streams.
// It deliberately has no disc, image, key-source, or drive-control options.
type FreeMKVFileProcessor struct {
	Executable  string
	ReaderDrive string
	StagingDir  string
	Timeout     time.Duration
}

func (p FreeMKVFileProcessor) Process(ctx context.Context, source, destination string) error {
	sourceArg, err := freeMKVStagedSourceArgument(p.StagingDir, p.ReaderDrive, source)
	if err != nil {
		return err
	}
	destinationArg, err := freeMKVDestinationArgument(source, destination)
	if err != nil {
		return err
	}
	executable := filepath.Clean(strings.TrimSpace(p.Executable))
	if executable == "." || !isLocalAbsolutePath(executable) {
		return errors.New("FreeMKV executable must be configured as an absolute local path")
	}
	executableInfo, err := os.Lstat(executable)
	if err != nil {
		return fmt.Errorf("inspect configured FreeMKV executable: %w", err)
	}
	if !executableInfo.Mode().IsRegular() {
		return errors.New("configured FreeMKV executable is not a regular file")
	}

	timeout := p.Timeout
	if timeout <= 0 {
		timeout = defaultFreeMKVTimeout
	}
	processCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(processCtx, executable, sourceArg, destinationArg)
	output := &cappedOutput{limit: maxFreeMKVOutput}
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(processCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("FreeMKV file remux exceeded timeout %s: %w", timeout, processCtx.Err())
		}
		details := strings.TrimSpace(output.String())
		if details == "" {
			return fmt.Errorf("FreeMKV file remux failed: %w", err)
		}
		return fmt.Errorf("FreeMKV file remux failed: %w: %s", err, details)
	}
	return nil
}

func freeMKVStagedSourceArgument(stagingDir, readerDrive, source string) (string, error) {
	if !isLocalAbsolutePath(stagingDir) {
		return "", errors.New("FreeMKV requires an absolute local staging directory")
	}
	if strings.TrimSpace(readerDrive) == "" {
		return "", errors.New("FreeMKV requires the configured optical drive to remain excluded")
	}
	root, err := filepath.EvalSymlinks(stagingDir)
	if err != nil {
		return "", fmt.Errorf("resolve FreeMKV staging directory: %w", err)
	}
	resolvedSource, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", fmt.Errorf("resolve staged media file: %w", err)
	}
	if err := ensureWithinRoot(root, resolvedSource); err != nil {
		return "", errors.New("FreeMKV source must be inside the configured staging directory")
	}
	readerVolume := filepath.VolumeName(readerDrive)
	if runtime.GOOS == "windows" && readerVolume != "" &&
		strings.EqualFold(filepath.VolumeName(resolvedSource), readerVolume) {
		return "", errors.New("FreeMKV cannot process files from the configured optical-drive volume")
	}
	return freeMKVSourceArgument(resolvedSource)
}

func freeMKVSourceArgument(source string) (string, error) {
	if !isLocalAbsolutePath(source) {
		return "", errors.New("FreeMKV accepts only an absolute local media-file path")
	}
	info, err := os.Lstat(source)
	if err != nil {
		return "", fmt.Errorf("inspect staged media file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 {
		return "", errors.New("FreeMKV source must be a non-empty regular file")
	}

	schemeByExtension := map[string]string{
		".m2ts": "m2ts",
		".mkv":  "mkv",
		".mp4":  "mp4",
		".mpg":  "mpg",
		".mpeg": "mpg",
	}
	scheme, ok := schemeByExtension[strings.ToLower(filepath.Ext(source))]
	if !ok {
		return "", fmt.Errorf("FreeMKV file processing does not support source extension %q", filepath.Ext(source))
	}
	return scheme + "://" + filepath.Clean(source), nil
}

func freeMKVDestinationArgument(source, destination string) (string, error) {
	if !isLocalAbsolutePath(destination) {
		return "", errors.New("FreeMKV destination must be an absolute local file path")
	}
	if sameLocalPath(source, destination) {
		return "", errors.New("FreeMKV source and destination must be different files")
	}
	if _, err := os.Lstat(destination); err == nil {
		return "", errors.New("FreeMKV destination already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inspect FreeMKV destination: %w", err)
	}
	return "mkv://" + filepath.Clean(destination), nil
}

func isLocalAbsolutePath(path string) bool {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) || strings.HasPrefix(clean, string(filepath.Separator)+string(filepath.Separator)) {
		return false
	}
	if runtime.GOOS == "windows" && filepath.VolumeName(clean) == "" {
		return false
	}
	return true
}

func sameLocalPath(left, right string) bool {
	left, right = filepath.Clean(left), filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

type cappedOutput struct {
	mu     sync.Mutex
	buffer bytes.Buffer
	limit  int
}

func (b *cappedOutput) Write(data []byte) (int, error) {
	written := len(data)
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.buffer.Len()
	if remaining > 0 {
		if len(data) > remaining {
			data = data[:remaining]
		}
		_, _ = b.buffer.Write(data)
	}
	return written, nil
}

func (b *cappedOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}
