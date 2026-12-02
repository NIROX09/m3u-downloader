package disc

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxMakeMKVOutputBytes = 8 << 20

type MakeMKVReader struct {
	Executable string
	Drive      string
	Timeout    time.Duration

	runCommand func(context.Context, string, ...string) ([]byte, error)

	cacheMu sync.Mutex
	cache   map[string]cachedInspection
}

type cachedInspection struct {
	result    ReadResult
	createdAt time.Time
}

func (r *MakeMKVReader) ListDrives(ctx context.Context) ([]Drive, error) {
	return systemReader{}.ListDrives(ctx)
}

func (r *MakeMKVReader) Inspect(ctx context.Context, drive Drive) (ReadResult, error) {
	source, err := r.sourceForDrive(drive)
	if err != nil {
		return ReadResult{}, err
	}
	output, err := r.command(ctx, "-r", "info", source)
	if err != nil {
		return ReadResult{}, fmt.Errorf("MakeMKV disc inspection failed: %w", err)
	}
	result, err := parseMakeMKVInfo(output)
	if err != nil {
		return ReadResult{}, fmt.Errorf("parse MakeMKV disc information: %w", err)
	}
	cacheKey := r.cacheKey(drive)
	r.cacheMu.Lock()
	if r.cache == nil {
		r.cache = make(map[string]cachedInspection)
	}
	r.cache[cacheKey] = cachedInspection{result: result, createdAt: time.Now()}
	r.cacheMu.Unlock()
	return result, nil
}

func (r *MakeMKVReader) Read(
	ctx context.Context,
	drive Drive,
	outputDir string,
	progress ProgressFunc,
) (ReadResult, error) {
	return r.readTitles(ctx, drive, outputDir, progress, nil)
}

func (r *MakeMKVReader) ReadSelected(
	ctx context.Context,
	drive Drive,
	outputDir string,
	progress ProgressFunc,
	titleIDs []string,
) (ReadResult, error) {
	if len(titleIDs) == 0 {
		return ReadResult{}, errors.New("at least one MakeMKV title must be selected")
	}
	return r.readTitles(ctx, drive, outputDir, progress, titleIDs)
}

func (r *MakeMKVReader) readTitles(
	ctx context.Context,
	drive Drive,
	outputDir string,
	progress ProgressFunc,
	titleIDs []string,
) (ReadResult, error) {
	source, err := r.sourceForDrive(drive)
	if err != nil {
		return ReadResult{}, err
	}
	inspection, ok := r.cachedResult(r.cacheKey(drive))
	if !ok {
		inspection, err = r.Inspect(ctx, drive)
		if err != nil {
			return ReadResult{}, err
		}
	}
	if titleIDs != nil {
		selected := make(map[string]bool, len(titleIDs))
		for _, id := range titleIDs {
			if strings.TrimSpace(id) == "" {
				return ReadResult{}, fmt.Errorf("invalid or duplicate selected MakeMKV title %q", id)
			}
			if _, exists := selected[id]; exists {
				return ReadResult{}, fmt.Errorf("invalid or duplicate selected MakeMKV title %q", id)
			}
			selected[id] = false
		}
		selectedTitles := make([]Title, 0, len(titleIDs))
		for _, title := range inspection.Titles {
			if _, ok := selected[title.ID]; ok {
				selected[title.ID] = true
				selectedTitles = append(selectedTitles, title)
			}
		}
		for id, found := range selected {
			if !found {
				return ReadResult{}, fmt.Errorf("selected MakeMKV title %q is not present on the disc", id)
			}
		}
		inspection.Titles = selectedTitles
	}
	if strings.TrimSpace(outputDir) == "" {
		return ReadResult{}, errors.New("MakeMKV output directory is required")
	}
	if err := os.MkdirAll(outputDir, 0o700); err != nil {
		return ReadResult{}, fmt.Errorf("create MakeMKV output directory: %w", err)
	}
	totalBytes := int64(0)
	for _, title := range inspection.Titles {
		if title.SizeBytes > 0 && totalBytes > int64(^uint64(0)>>1)-title.SizeBytes {
			return ReadResult{}, errors.New("MakeMKV title size estimate overflow")
		}
		totalBytes += title.SizeBytes
	}
	reportProgress := progress
	if progress != nil {
		reportProgress = func(got, total int64) error {
			stagedBytes, err := stagedMkvProgressBytes(outputDir, inspection.Titles)
			if err != nil {
				return fmt.Errorf("measure MakeMKV output progress: %w", err)
			}
			if stagedBytes > got {
				got = stagedBytes
			}
			if total > 0 && got > total {
				got = total
			}
			return progress(got, total)
		}
	}
	if progress != nil {
		if err := reportProgress(0, totalBytes); err != nil {
			return ReadResult{}, err
		}
	}
	if titleIDs == nil {
		if _, err := r.commandWithProgress(ctx, reportProgress, totalBytes, "-r", "mkv", source, "all", outputDir); err != nil {
			return ReadResult{}, fmt.Errorf("MakeMKV title extraction failed: %w", err)
		}
	} else {
		completedEstimate := int64(0)
		for _, title := range inspection.Titles {
			titleProgress := progress
			if progress != nil {
				base := completedEstimate
				titleProgress = func(got, _ int64) error {
					reported := base + got
					stagedBytes, err := stagedMkvProgressBytes(outputDir, inspection.Titles)
					if err != nil {
						return fmt.Errorf("measure MakeMKV output progress: %w", err)
					}
					if stagedBytes > reported {
						reported = stagedBytes
					}
					if reported > totalBytes {
						reported = totalBytes
					}
					return progress(reported, totalBytes)
				}
			}
			if _, err := r.commandWithProgress(
				ctx, titleProgress, title.SizeBytes, "-r", "mkv", source, title.ID, outputDir,
			); err != nil {
				return ReadResult{}, fmt.Errorf("MakeMKV title extraction failed for title %q: %w", title.ID, err)
			}
			completedEstimate += title.SizeBytes
			if progress != nil {
				if err := progress(completedEstimate, totalBytes); err != nil {
					return ReadResult{}, err
				}
			}
		}
	}

	files, err := mkvFiles(outputDir)
	if err != nil {
		return ReadResult{}, err
	}
	if len(files) != len(inspection.Titles) {
		return ReadResult{}, fmt.Errorf(
			"MakeMKV produced %d MKV files for %d inspected titles",
			len(files), len(inspection.Titles),
		)
	}
	byName := make(map[string]string, len(files))
	for _, path := range files {
		byName[strings.ToLower(filepath.Base(path))] = path
	}
	result := inspection
	result.Titles = make([]Title, 0, len(inspection.Titles))
	for _, title := range inspection.Titles {
		name := strings.ToLower(filepath.Base(title.StagedFile))
		path, exists := byName[name]
		if !exists {
			return ReadResult{}, fmt.Errorf("MakeMKV output for title %q is missing", title.ID)
		}
		info, err := os.Stat(path)
		if err != nil {
			return ReadResult{}, fmt.Errorf("inspect MakeMKV output for title %q: %w", title.ID, err)
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 {
			return ReadResult{}, fmt.Errorf("MakeMKV output for title %q is empty or not a regular file", title.ID)
		}
		title.StagedFile = filepath.Base(path)
		title.SizeBytes = info.Size()
		result.Titles = append(result.Titles, title)
	}
	if progress != nil {
		if err := progress(totalBytes, totalBytes); err != nil {
			return ReadResult{}, err
		}
	}
	r.cacheMu.Lock()
	delete(r.cache, r.cacheKey(drive))
	r.cacheMu.Unlock()
	return result, nil
}

func stagedMkvProgressBytes(root string, titles []Title) (int64, error) {
	total := int64(0)
	for _, title := range titles {
		path := filepath.Join(root, filepath.Base(title.StagedFile))
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("inspect staged file %q: %w", title.StagedFile, err)
		}
		if !info.Mode().IsRegular() || info.Size() < 0 {
			return 0, fmt.Errorf("staged file %q is not a regular file", title.StagedFile)
		}
		size := info.Size()
		if title.SizeBytes > 0 && size > title.SizeBytes {
			size = title.SizeBytes
		}
		if total > int64(^uint64(0)>>1)-size {
			return 0, errors.New("MakeMKV output progress overflow")
		}
		total += size
	}
	return total, nil
}

func (r *MakeMKVReader) sourceForDrive(drive Drive) (string, error) {
	if !drive.MediaPresent {
		return "", errors.New("no disc is present in the selected optical drive")
	}
	driveID := strings.TrimSpace(drive.ID)
	configuredDrive := strings.TrimSpace(r.Drive)
	if configuredDrive != "" && !strings.EqualFold(strings.TrimRight(driveID, `\/`), strings.TrimRight(configuredDrive, `\/`)) {
		return "", fmt.Errorf("selected drive %q does not match configured drive %q", driveID, configuredDrive)
	}
	driveID = strings.TrimRight(driveID, `\/`)
	if len(driveID) != 2 || driveID[1] != ':' ||
		!((driveID[0] >= 'A' && driveID[0] <= 'Z') || (driveID[0] >= 'a' && driveID[0] <= 'z')) {
		return "", fmt.Errorf("unsupported Windows optical drive identifier %q", drive.ID)
	}
	return "dev:" + driveID, nil
}

func (r *MakeMKVReader) cachedResult(driveID string) (ReadResult, bool) {
	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()
	entry, ok := r.cache[driveID]
	if !ok || time.Since(entry.createdAt) > 2*time.Minute {
		delete(r.cache, driveID)
		return ReadResult{}, false
	}
	return entry.result, true
}

func (r *MakeMKVReader) cacheKey(drive Drive) string {
	return strings.ToUpper(strings.TrimSpace(drive.ID)) + ":" + strings.TrimSpace(drive.MediaID)
}

func (r *MakeMKVReader) command(ctx context.Context, args ...string) ([]byte, error) {
	if r.runCommand != nil {
		return r.runCommand(ctx, r.Executable, args...)
	}
	output, err := runBoundedCommand(ctx, r.Executable, r.timeout(), args...)
	if err != nil {
		return output, withMakeMKVMessage(err, output)
	}
	return output, nil
}

func (r *MakeMKVReader) commandWithProgress(
	ctx context.Context,
	progress ProgressFunc,
	totalBytes int64,
	args ...string,
) ([]byte, error) {
	if r.runCommand != nil {
		output, err := r.runCommand(ctx, r.Executable, args...)
		if err != nil {
			return output, err
		}
		if progress != nil {
			if err := progress(totalBytes, totalBytes); err != nil {
				return output, err
			}
		}
		return output, nil
	}
	commandCtx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()
	executable, err := r.validateExecutable(r.Executable)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(commandCtx, executable, args...)
	output := &boundedBuffer{limit: maxMakeMKVOutputBytes}
	progressOutput := &makeMKVProgressWriter{output: output}
	cmd.Stdout = progressOutput
	cmd.Stderr = progressOutput

	done := make(chan struct{})
	progressErr := make(chan error, 1)
	var progressWG sync.WaitGroup
	if progress != nil {
		progressWG.Add(1)
		go func() {
			defer progressWG.Done()
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-commandCtx.Done():
					return
				case <-ticker.C:
					if err := progress(progressOutput.BytesRead(totalBytes), totalBytes); err != nil {
						select {
						case progressErr <- err:
						default:
						}
						cancel()
						return
					}
				}
			}
		}()
	}
	runErr := cmd.Run()
	close(done)
	progressWG.Wait()
	select {
	case err := <-progressErr:
		return output.Bytes(), err
	default:
	}
	if runErr != nil {
		if errors.Is(commandCtx.Err(), context.DeadlineExceeded) {
			return output.Bytes(), fmt.Errorf("MakeMKV command timed out after %s", r.timeout())
		}
		if ctx.Err() != nil {
			return output.Bytes(), ctx.Err()
		}
		return output.Bytes(), withMakeMKVMessage(fmt.Errorf("run MakeMKV command: %w", runErr), output.Bytes())
	}
	if output.overflow {
		return nil, fmt.Errorf("MakeMKV output exceeded %d bytes", maxMakeMKVOutputBytes)
	}
	return output.Bytes(), nil
}

func withMakeMKVMessage(err error, output []byte) error {
	message := lastMakeMKVMessage(output)
	if message == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, message)
}

func lastMakeMKVMessage(output []byte) string {
	var last string
	for _, line := range strings.Split(string(output), "\n") {
		tag, values, err := parseRobotLine(strings.TrimSpace(line))
		if err != nil || tag != "MSG" || len(values) < 4 {
			continue
		}
		message := strings.TrimSpace(values[3])
		if message == "" || strings.Contains(strings.ToLower(message), "task completed successfully") ||
			strings.Contains(strings.ToLower(message), "aufgabe wurde erfolgreich abgeschlossen") {
			continue
		}
		last = message
	}
	if len(last) > 300 {
		last = last[:300]
	}
	return last
}

func (r *MakeMKVReader) timeout() time.Duration {
	if r.Timeout > 0 {
		return r.Timeout
	}
	return 6 * time.Hour
}

type makeMKVProgressWriter struct {
	output *boundedBuffer

	mu         sync.Mutex
	line       []byte
	discarding bool
	progress   int64
	maximum    int64
}

func (w *makeMKVProgressWriter) Write(value []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	written, err := w.output.Write(value)
	for len(value) > 0 {
		newline := bytes.IndexByte(value, '\n')
		if newline < 0 {
			w.appendLine(value)
			break
		}
		w.appendLine(value[:newline])
		if !w.discarding {
			w.recordProgress(w.line)
		}
		w.line = w.line[:0]
		w.discarding = false
		value = value[newline+1:]
	}
	return written, err
}

func (w *makeMKVProgressWriter) appendLine(value []byte) {
	if w.discarding {
		return
	}
	if len(w.line)+len(value) > 4096 {
		w.line = w.line[:0]
		w.discarding = true
		return
	}
	w.line = append(w.line, value...)
}

func (w *makeMKVProgressWriter) recordProgress(line []byte) {
	tag, values, err := parseRobotLine(strings.TrimSpace(string(line)))
	if err != nil || tag != "PRGV" || len(values) != 3 {
		return
	}
	if _, err := strconv.ParseInt(values[0], 10, 64); err != nil {
		return
	}
	progress, err := strconv.ParseInt(values[1], 10, 64)
	if err != nil {
		return
	}
	maximum, err := strconv.ParseInt(values[2], 10, 64)
	if err != nil || maximum <= 0 {
		return
	}
	if progress < 0 {
		progress = 0
	} else if progress > maximum {
		progress = maximum
	}
	w.progress = progress
	w.maximum = maximum
}

func (w *makeMKVProgressWriter) BytesRead(totalBytes int64) int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	if totalBytes <= 0 || w.maximum <= 0 || w.progress <= 0 {
		return 0
	}
	if w.progress >= w.maximum {
		return totalBytes
	}
	high, low := bits.Mul64(uint64(totalBytes), uint64(w.progress))
	result, _ := bits.Div64(high, low, uint64(w.maximum))
	return int64(result)
}

func (r *MakeMKVReader) validateExecutable(path string) (string, error) {
	if strings.TrimSpace(path) == "" || !filepath.IsAbs(path) {
		return "", errors.New("MakeMKV executable path must be absolute")
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("MakeMKV executable unavailable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("MakeMKV executable is not a regular file")
	}
	return path, nil
}

func runBoundedCommand(ctx context.Context, executable string, timeout time.Duration, args ...string) ([]byte, error) {
	if strings.TrimSpace(executable) == "" || !filepath.IsAbs(executable) {
		return nil, errors.New("executable path must be absolute")
	}
	info, err := os.Stat(executable)
	if err != nil {
		return nil, fmt.Errorf("executable unavailable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("executable is not a regular file")
	}
	commandCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(commandCtx, executable, args...)
	output := &boundedBuffer{limit: maxMakeMKVOutputBytes}
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Run(); err != nil {
		if errors.Is(commandCtx.Err(), context.DeadlineExceeded) {
			return output.Bytes(), fmt.Errorf("command timed out after %s", timeout)
		}
		if ctx.Err() != nil {
			return output.Bytes(), ctx.Err()
		}
		return output.Bytes(), fmt.Errorf("command failed: %w", err)
	}
	if output.overflow {
		return nil, fmt.Errorf("command output exceeded %d bytes", maxMakeMKVOutputBytes)
	}
	return output.Bytes(), nil
}

type boundedBuffer struct {
	mu       sync.Mutex
	buffer   bytes.Buffer
	limit    int
	overflow bool
}

func (b *boundedBuffer) Write(value []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buffer.Len()+len(value) > b.limit {
		b.overflow = true
		remaining := b.limit - b.buffer.Len()
		if remaining > 0 {
			_, _ = b.buffer.Write(value[:remaining])
		}
		return len(value), nil
	}
	return b.buffer.Write(value)
}

func (b *boundedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buffer.Bytes()...)
}

func parseMakeMKVInfo(output []byte) (ReadResult, error) {
	result := ReadResult{MediaType: "unknown"}
	titles := make(map[int]*Title)
	for _, line := range strings.Split(string(output), "\n") {
		tag, values, err := parseRobotLine(strings.TrimSpace(line))
		if err != nil || len(values) == 0 {
			continue
		}
		switch tag {
		case "CINFO":
			if len(values) >= 3 && values[0] == "1" {
				result.MediaType = normalizeMakeMKVMediaType(values[2])
			}
			if len(values) >= 3 && (values[0] == "2" || values[0] == "30") && result.VolumeName == "" {
				result.VolumeName = values[2]
			}
		case "TINFO":
			if len(values) < 4 {
				continue
			}
			titleID, err := strconv.Atoi(values[0])
			if err != nil || titleID < 0 {
				return ReadResult{}, fmt.Errorf("invalid MakeMKV title id %q", values[0])
			}
			attributeID, err := strconv.Atoi(values[1])
			if err != nil {
				return ReadResult{}, fmt.Errorf("invalid MakeMKV title attribute %q", values[1])
			}
			title := titles[titleID]
			if title == nil {
				title = &Title{ID: strconv.Itoa(titleID), Kind: "unknown"}
				titles[titleID] = title
			}
			switch attributeID {
			case 9:
				title.DurationSec = parseMakeMKVDuration(values[3])
			case 11:
				title.SizeBytes, err = strconv.ParseInt(values[3], 10, 64)
				if err != nil || title.SizeBytes <= 0 {
					return ReadResult{}, fmt.Errorf("invalid size estimate for MakeMKV title %d", titleID)
				}
			case 27:
				name := filepath.Base(strings.ReplaceAll(values[3], `\`, `/`))
				if name == "." || strings.TrimSpace(name) == "" || !strings.EqualFold(filepath.Ext(name), ".mkv") {
					return ReadResult{}, fmt.Errorf("invalid output filename for MakeMKV title %d", titleID)
				}
				title.StagedFile = name
			case 49:
				title.Name = strings.TrimSpace(values[3])
			}
		}
	}
	if len(titles) == 0 {
		return ReadResult{}, errors.New("MakeMKV returned no titles")
	}
	titleIDs := make([]int, 0, len(titles))
	for id := range titles {
		titleIDs = append(titleIDs, id)
	}
	sort.Ints(titleIDs)
	seenFiles := make(map[string]struct{}, len(titles))
	for _, id := range titleIDs {
		title := titles[id]
		if title.StagedFile == "" || title.SizeBytes <= 0 {
			return ReadResult{}, fmt.Errorf("MakeMKV title %d is missing a filename or positive size estimate", id)
		}
		if title.Name == "" {
			title.Name = strings.TrimSuffix(title.StagedFile, filepath.Ext(title.StagedFile))
		}
		key := strings.ToLower(title.StagedFile)
		if _, exists := seenFiles[key]; exists {
			return ReadResult{}, fmt.Errorf("MakeMKV returned duplicate output filename %q", title.StagedFile)
		}
		seenFiles[key] = struct{}{}
		result.Titles = append(result.Titles, *title)
	}
	return result, nil
}

func parseRobotLine(line string) (string, []string, error) {
	separator := strings.IndexByte(line, ':')
	if separator <= 0 {
		return "", nil, errors.New("invalid robot line")
	}
	reader := csv.NewReader(strings.NewReader(line[separator+1:]))
	reader.FieldsPerRecord = -1
	values, err := reader.Read()
	if err != nil {
		return "", nil, err
	}
	return line[:separator], values, nil
}

func normalizeMakeMKVMediaType(value string) string {
	lower := strings.ToLower(value)
	switch {
	case strings.Contains(lower, "dvd"):
		return "dvd"
	case strings.Contains(lower, "blu"):
		return "bluray"
	default:
		return "unknown"
	}
}

func parseMakeMKVDuration(value string) int64 {
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return 0
	}
	hours, hourErr := strconv.ParseInt(parts[0], 10, 64)
	minutes, minuteErr := strconv.ParseInt(parts[1], 10, 64)
	seconds, secondErr := strconv.ParseInt(parts[2], 10, 64)
	if hourErr != nil || minuteErr != nil || secondErr != nil ||
		hours < 0 || minutes < 0 || minutes > 59 || seconds < 0 || seconds > 59 {
		return 0
	}
	return hours*3600 + minutes*60 + seconds
}

func mkvFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("MakeMKV output %q is not a regular file", path)
		}
		if strings.EqualFold(filepath.Ext(entry.Name()), ".mkv") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list MakeMKV output files: %w", err)
	}
	return files, nil
}
