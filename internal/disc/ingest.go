package disc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/plex"
	"github.com/Thiritin/m3u-downloader/internal/store"
)

type Ingestor struct {
	Reader       Reader
	Identifier   Identifier
	Store        *store.Store
	StagingDir   string
	MoviesDir    string
	SeriesDir    string
	MinFreeBytes uint64
	Space        func(string) (StorageSpace, error)
	Logger       *slog.Logger
	readMu       sync.Mutex
}

const DefaultMinFreeBytes uint64 = 10 * 1024 * 1024 * 1024

func (i *Ingestor) CleanupInterruptedReads() error {
	if strings.TrimSpace(i.StagingDir) == "" {
		return errors.New("disc staging directory is required")
	}
	root, err := filepath.Abs(i.StagingDir)
	if err != nil {
		return fmt.Errorf("resolve staging directory: %w", err)
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list staging directory: %w", err)
	}
	staleBefore := time.Now().Add(-24 * time.Hour)
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), ".reading-") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect interrupted read directory %q: %w", entry.Name(), err)
		}
		if info.ModTime().After(staleBefore) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			return fmt.Errorf("remove interrupted read directory %q: %w", entry.Name(), err)
		}
	}
	return nil
}

// Ingest reads and atomically stages every title returned by the reader, then
// persists all staged titles as one queue operation.
func (i *Ingestor) Ingest(ctx context.Context, drive Drive, mode string, progress ProgressFunc) (ids []int64, err error) {
	return i.ingest(ctx, drive, mode, nil, nil, progress)
}

func (i *Ingestor) IngestSelected(
	ctx context.Context,
	drive Drive,
	mode string,
	titleIDs []string,
	progress ProgressFunc,
) ([]int64, error) {
	if len(titleIDs) == 0 {
		return nil, errors.New("at least one disc title must be selected")
	}
	return i.ingest(ctx, drive, mode, titleIDs, nil, progress)
}

func (i *Ingestor) IngestSelectedWithRecognition(
	ctx context.Context,
	drive Drive,
	mode string,
	titleIDs []string,
	recognitionJSON string,
	progress ProgressFunc,
) ([]int64, error) {
	if len(titleIDs) == 0 {
		return nil, errors.New("at least one disc title must be selected")
	}
	var identifications map[string]Identification
	if strings.TrimSpace(recognitionJSON) != "" {
		if err := json.Unmarshal([]byte(recognitionJSON), &identifications); err != nil {
			return nil, fmt.Errorf("decode selected disc identification: %w", err)
		}
	}
	return i.ingest(ctx, drive, mode, titleIDs, identifications, progress)
}

func (i *Ingestor) ingest(
	ctx context.Context,
	drive Drive,
	mode string,
	selectedTitleIDs []string,
	cachedIdentifications map[string]Identification,
	progress ProgressFunc,
) (ids []int64, err error) {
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
	if strings.TrimSpace(drive.MediaID) != "" {
		exists, err := i.Store.DiscKeyExists(ctx, drive.MediaID)
		if err != nil {
			return nil, fmt.Errorf("check whether disc was already staged: %w", err)
		}
		if exists {
			return nil, ErrDiscAlreadyStaged
		}
	}
	inspection, err := i.Reader.Inspect(ctx, drive)
	if err != nil {
		return nil, fmt.Errorf("inspect disc before reading: %w", err)
	}
	if err := ValidateMediaType(inspection.MediaType); err != nil {
		return nil, err
	}
	if selectedTitleIDs != nil {
		_, ok := i.Reader.(SelectedTitleReader)
		if !ok {
			return nil, ErrReadUnavailable
		}
		selected := make(map[string]bool, len(selectedTitleIDs))
		for _, id := range selectedTitleIDs {
			if strings.TrimSpace(id) == "" {
				return nil, fmt.Errorf("invalid or duplicate selected disc title %q", id)
			}
			if _, exists := selected[id]; exists {
				return nil, fmt.Errorf("invalid or duplicate selected disc title %q", id)
			}
			selected[id] = false
		}
		selectedTitles := make([]Title, 0, len(selectedTitleIDs))
		for _, title := range inspection.Titles {
			if _, ok := selected[title.ID]; ok {
				selected[title.ID] = true
				selectedTitles = append(selectedTitles, title)
			}
		}
		for id, found := range selected {
			if !found {
				return nil, fmt.Errorf("selected disc title %q is not present on the disc", id)
			}
		}
		inspection.Titles = selectedTitles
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
	var result ReadResult
	if selectedTitleIDs == nil {
		result, err = i.Reader.Read(ctx, drive, temporaryDir, guardedProgress)
	} else {
		result, err = i.Reader.(SelectedTitleReader).ReadSelected(
			ctx, drive, temporaryDir, guardedProgress, selectedTitleIDs,
		)
	}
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
	identifications := cachedIdentifications
	var identifyErr error
	if i.Identifier != nil {
		freshIdentifications, err := i.Identifier.Identify(ctx, drive, result)
		if err != nil {
			identifyErr = err
			i.logger().Warn("automatic disc identification failed",
				"drive", drive.ID, "disc", result.VolumeName, "err", err)
		} else {
			identifications = mergeIdentifications(cachedIdentifications, freshIdentifications)
		}
	}
	if i.Identifier != nil || len(identifications) > 0 {
		for index := range inputs {
			identification, found := identificationForFile(inputs[index].SourcePath, identifications)
			if found && identification.Confidence == "high" {
				if err := i.applyAutomaticMapping(&inputs[index], identification); err != nil {
					i.logger().Warn("automatic disc title mapping unavailable",
						"drive", drive.ID, "file", filepath.Base(inputs[index].SourcePath),
						"title", identification.Title, "err", err)
				}
			}
			data, marshalErr := recognitionJSONForFile(
				inputs[index].SourcePath, identifications, identifyErr,
			)
			if marshalErr != nil {
				return nil, fmt.Errorf("encode disc identification for %q: %w", inputs[index].SourcePath, marshalErr)
			}
			inputs[index].RecognitionJSON = data
		}
	}
	rawDiscName := strings.TrimSpace(result.VolumeName)
	if strings.TrimSpace(result.VolumeName) == "" {
		rawDiscName = drive.VolumeName
	}
	if strings.TrimSpace(rawDiscName) == "" {
		rawDiscName = drive.MediaID
	}
	discName := sanitizeDiscName(rawDiscName)
	if err := prefixStagedFiles(inputs, temporaryDir, discName); err != nil {
		return nil, fmt.Errorf("prefix staged files with disc name: %w", err)
	}
	stagingID := strings.TrimPrefix(filepath.Base(temporaryDir), ".reading-")
	finalDir := filepath.Join(root, discName+"-staged-"+stagingID)
	discKey := strings.TrimSpace(drive.MediaID)
	if discKey == "" {
		discKey = filepath.Base(finalDir)
	}
	manifest := DiscManifest{
		Version: 1, DiscKey: discKey, DriveID: drive.ID,
		MediaType: result.MediaType, VolumeName: strings.TrimSpace(result.VolumeName),
		ReadAt: time.Now().UTC(),
		Files:  make([]DiscManifestFile, 0, len(inputs)),
	}
	if manifest.VolumeName == "" {
		manifest.VolumeName = drive.VolumeName
	}
	manifest.Metadata = result
	manifest.Metadata.Titles = append([]Title(nil), result.Titles...)
	for index := range manifest.Metadata.Titles {
		manifest.Metadata.Titles[index].StagedFile = filepath.Base(manifest.Metadata.Titles[index].StagedFile)
	}
	for index, input := range inputs {
		relative, err := filepath.Rel(temporaryDir, input.SourcePath)
		if err != nil || relative == "." || filepath.IsAbs(relative) ||
			relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return nil, errors.New("reader returned a staged path outside the disc folder")
		}
		title := result.Titles[index]
		originalFilename := filepath.Base(title.StagedFile)
		if originalFilename == "." || originalFilename == "" {
			originalFilename = filepath.Base(input.SourcePath)
		}
		identification, _ := identificationForFile(input.SourcePath, identifications)
		manifest.Files = append(manifest.Files, DiscManifestFile{
			TitleID: title.ID, OriginalFilename: originalFilename,
			OriginalTitle: title.Name, DiscSourceFilename: identification.DiscSourceFilename,
			StagedFilename:  filepath.Base(input.SourcePath),
			SizeBytes:       input.TotalBytes,
			CurrentLocation: filepath.Join(finalDir, relative), TransferStatus: "staged",
			Recognition: encodeManifestRecognition(input.RecognitionJSON),
			Mapping: store.DiscJobMapping{
				ItemType: input.ItemType, Title: input.Title, ParentTitle: input.ParentTitle,
				ExtraScope: input.ExtraScope, ExtraCategory: input.ExtraCategory, Year: input.Year,
				SeriesTitle: input.SeriesTitle, SeasonNumber: input.SeasonNumber,
				EpisodeNumber: input.EpisodeNumber, DestPath: input.DestPath,
			},
		})
	}
	if err := WriteDiscManifest(filepath.Join(temporaryDir, DiscManifestFilename), manifest); err != nil {
		return nil, fmt.Errorf("write disc manifest: %w", err)
	}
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
		inputs[index].DiscKey = discKey
		inputs[index].SourcePath = filepath.Join(finalDir, relative)
		inputs[index].ManifestPath = filepath.Join(finalDir, DiscManifestFilename)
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

func (i *Ingestor) applyAutomaticMapping(
	job *store.NewDiscJob,
	identification Identification,
) error {
	switch identification.ItemType {
	case "movie":
		title := strings.TrimSpace(identification.Title)
		if title == "" || i.MoviesDir == "" {
			return errors.New("movie title and destination root are required")
		}
		job.ItemType = "movie"
		job.Title = title
		job.Year = identification.Year
		job.DestPath = plex.MoviePath(i.MoviesDir, title, identification.Year)
	case "extra":
		title := strings.TrimSpace(identification.Title)
		category := strings.TrimSpace(identification.ExtraCategory)
		if title == "" || category == "" {
			return errors.New("extra title and Plex category are required")
		}
		var destination string
		var err error
		switch identification.ExtraScope {
		case "movie":
			parentTitle := strings.TrimSpace(identification.SeriesTitle)
			if parentTitle == "" || i.MoviesDir == "" {
				return errors.New("movie extra parent and destination root are required")
			}
			destination, err = plex.MovieExtraPath(
				i.MoviesDir, parentTitle, identification.Year, title, category,
			)
			job.ParentTitle = parentTitle
		case "series":
			seriesTitle := strings.TrimSpace(identification.SeriesTitle)
			if seriesTitle == "" || identification.SeasonNumber < 0 || i.SeriesDir == "" {
				return errors.New("series extra metadata and destination root are required")
			}
			if identification.EpisodeNumber > 0 {
				destination, err = plex.EpisodeExtraPath(
					i.SeriesDir, seriesTitle, identification.SeasonNumber,
					identification.EpisodeNumber, category,
				)
			} else {
				destination, err = plex.SeriesExtraPath(
					i.SeriesDir, seriesTitle, identification.SeasonNumber, title, category,
				)
			}
			job.SeriesTitle = seriesTitle
			job.SeasonNumber = identification.SeasonNumber
			job.EpisodeNumber = identification.EpisodeNumber
		default:
			return fmt.Errorf("unsupported extra scope %q", identification.ExtraScope)
		}
		if err != nil {
			return err
		}
		job.ItemType = "extra"
		job.Title = title
		job.ExtraScope = identification.ExtraScope
		job.ExtraCategory = category
		job.Year = identification.Year
		job.DestPath = destination
	case "episode":
		seriesTitle := strings.TrimSpace(identification.SeriesTitle)
		if seriesTitle == "" || identification.SeasonNumber < 0 ||
			identification.EpisodeNumber < 1 || i.SeriesDir == "" {
			return errors.New("episode metadata and destination root are required")
		}
		job.ItemType = "episode"
		job.Title = strings.TrimSpace(identification.Title)
		job.SeriesTitle = seriesTitle
		job.SeasonNumber = identification.SeasonNumber
		job.EpisodeNumber = identification.EpisodeNumber
		job.DestPath = plex.EpisodePath(
			i.SeriesDir, seriesTitle, identification.SeasonNumber, identification.EpisodeNumber,
		)
	}
	return nil
}

func sanitizeDiscName(name string) string {
	name = strings.TrimSpace(plex.Sanitize(name))
	if name == "" {
		return "Disc"
	}
	return name
}

func prefixStagedFiles(inputs []store.NewDiscJob, root, discName string) error {
	prefix := sanitizeDiscName(discName) + "_"
	for index := range inputs {
		source := inputs[index].SourcePath
		relative, err := filepath.Rel(root, source)
		if err != nil || relative == "." || filepath.IsAbs(relative) ||
			relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return fmt.Errorf("staged source %q is outside the temporary disc directory", source)
		}
		base := filepath.Base(source)
		if strings.HasPrefix(strings.ToLower(base), strings.ToLower(prefix)) {
			continue
		}
		target := filepath.Join(filepath.Dir(source), prefix+base)
		if _, err := os.Lstat(target); err == nil {
			return fmt.Errorf("prefixed staged filename %q already exists", target)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect prefixed staged filename %q: %w", target, err)
		}
		if err := os.Rename(source, target); err != nil {
			return fmt.Errorf("rename staged file %q: %w", source, err)
		}
		inputs[index].SourcePath = target
	}
	return nil
}

func (i *Ingestor) ReidentifyStagedDisc(ctx context.Context, drive Drive) error {
	if i.Identifier == nil {
		return nil
	}
	if i.Reader == nil {
		return ErrReaderUnavailable
	}
	if i.Store == nil {
		return errors.New("disc job store is required")
	}
	if strings.TrimSpace(drive.MediaID) == "" {
		return errors.New("disc identity is required to re-identify staged files")
	}
	jobs, err := i.Store.ListDiscJobs(ctx)
	if err != nil {
		return fmt.Errorf("list staged disc jobs for identification: %w", err)
	}
	var pending []store.DiscJobRow
	for _, job := range jobs {
		if job.DiscKey == drive.MediaID &&
			(job.RecognitionJSON == "" || identificationLookupIsStale(job.RecognitionJSON)) {
			pending = append(pending, job)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	result, err := i.Reader.Inspect(ctx, drive)
	if err != nil {
		return fmt.Errorf("inspect inserted disc for staged-file identification: %w", err)
	}
	if err := ValidateMediaType(result.MediaType); err != nil {
		return fmt.Errorf("inspect inserted disc for staged-file identification: %w", err)
	}
	for _, job := range pending {
		if job.MediaType != "unknown" && job.MediaType != result.MediaType {
			return fmt.Errorf("inserted disc media type %q does not match staged disc type %q",
				result.MediaType, job.MediaType)
		}
	}
	identifications, identifyErr := i.Identifier.Identify(ctx, drive, result)
	if identifyErr != nil {
		i.logger().Warn("staged disc identification failed",
			"drive", drive.ID, "disc", drive.VolumeName, "err", identifyErr)
	}
	for _, job := range pending {
		recognition, err := recognitionJSONForFile(job.SourcePath, identifications, identifyErr)
		if err != nil {
			return fmt.Errorf("encode identification for staged disc job %d: %w", job.ID, err)
		}
		if job.RecognitionJSON == "" {
			err = i.Store.UpdateDiscJobRecognition(ctx, job.ID, recognition)
		} else {
			err = i.Store.ReplaceDiscJobRecognition(ctx, job.ID, job.RecognitionJSON, recognition)
		}
		if err != nil {
			return fmt.Errorf("save identification for staged disc job %d: %w", job.ID, err)
		}
	}
	return nil
}

func recognitionJSONForFile(
	sourcePath string,
	identifications map[string]Identification,
	identifyErr error,
) (string, error) {
	identification, exists := identificationForFile(sourcePath, identifications)
	if !exists {
		if identifyErr != nil {
			message := []rune(identifyErr.Error())
			if len(message) > 512 {
				message = message[:512]
			}
			identification = Identification{
				Confidence: "low",
				Methods:    []string{"TheDiscDB"},
				Warnings:   []string{"Automatic lookup failed: " + string(message)},
			}
		} else {
			identification = Identification{
				Confidence: "low",
				Methods:    []string{"TheDiscDB"},
				Warnings:   []string{"No unique verified match; manual review required."},
			}
		}
	}
	if identification.LookupVersion == 0 {
		identification.LookupVersion = theDiscDBLookupVersion
	}
	data, err := json.Marshal(identification)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func identificationForFile(
	sourcePath string,
	identifications map[string]Identification,
) (Identification, bool) {
	key := strings.ToLower(filepath.Base(sourcePath))
	if identification, exists := identifications[key]; exists {
		return identification, true
	}
	var matched Identification
	found := false
	for candidateKey, candidate := range identifications {
		candidateKey = strings.ToLower(filepath.Base(candidateKey))
		if !strings.HasSuffix(key, "_"+candidateKey) {
			continue
		}
		if found {
			return Identification{}, false
		}
		matched = candidate
		found = true
	}
	return matched, found
}

func mergeIdentifications(
	cached map[string]Identification,
	fresh map[string]Identification,
) map[string]Identification {
	if len(cached) == 0 && len(fresh) == 0 {
		return nil
	}
	merged := make(map[string]Identification, len(cached)+len(fresh))
	for key, identification := range cached {
		merged[strings.ToLower(filepath.Base(key))] = identification
	}
	for key, identification := range fresh {
		key = strings.ToLower(filepath.Base(key))
		cachedIdentification, exists := merged[key]
		if !exists || identification.Confidence == "high" || cachedIdentification.Confidence != "high" {
			merged[key] = identification
			continue
		}
		if cachedIdentification.DiscSourceFilename == "" {
			cachedIdentification.DiscSourceFilename = identification.DiscSourceFilename
		}
		if cachedIdentification.ExtraCategory == "" {
			cachedIdentification.ExtraCategory = identification.ExtraCategory
		}
		if cachedIdentification.ExtraScope == "" {
			cachedIdentification.ExtraScope = identification.ExtraScope
		}
		merged[key] = cachedIdentification
	}
	return merged
}

func identificationLookupIsStale(data string) bool {
	var identification Identification
	if err := json.Unmarshal([]byte(data), &identification); err != nil {
		return false
	}
	return identification.LookupVersion < theDiscDBLookupVersion
}

func (i *Ingestor) logger() *slog.Logger {
	if i.Logger != nil {
		return i.Logger
	}
	return slog.Default()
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
