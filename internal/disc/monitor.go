package disc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/store"
)

type AutomaticReader struct {
	Reader       Reader
	Ingestor     *Ingestor
	Drive        string
	PollInterval time.Duration
	Logger       *slog.Logger
}

func (a *AutomaticReader) Run(ctx context.Context) error {
	if a.Reader == nil {
		return ErrReaderUnavailable
	}
	if a.Ingestor == nil || a.Ingestor.Store == nil {
		return errors.New("automatic disc reader requires an ingestor and store")
	}
	if strings.TrimSpace(a.Drive) == "" {
		return errors.New("automatic disc reader requires a configured drive")
	}
	if recovered, err := a.Ingestor.Store.RecoverInterruptedDiscReads(ctx); err != nil {
		return fmt.Errorf("recover interrupted disc reads: %w", err)
	} else if recovered > 0 {
		a.logger().Warn("recovered interrupted disc reads", "count", recovered)
	}
	if err := a.Ingestor.Store.RecoverInterruptedDiscTitlePreviews(ctx); err != nil {
		return fmt.Errorf("recover interrupted disc title previews: %w", err)
	}
	if recovered, err := a.Ingestor.Store.RecoverInterruptedDiscRereads(ctx); err != nil {
		return fmt.Errorf("recover interrupted disc reread requests: %w", err)
	} else if recovered > 0 {
		a.logger().Warn("requeued interrupted disc reread requests", "count", recovered)
	}
	if err := a.Ingestor.CleanupInterruptedReads(); err != nil {
		return fmt.Errorf("clean interrupted disc reads: %w", err)
	}
	interval := a.PollInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	retryAfter := make(map[string]time.Time)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if err := a.scan(ctx, retryAfter); err != nil && !errors.Is(err, context.Canceled) {
			a.logger().Error("scan optical drive", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (a *AutomaticReader) scan(ctx context.Context, retryAfter map[string]time.Time) error {
	request, err := a.Ingestor.Store.ClaimDiscReread(ctx, a.Drive)
	if err != nil {
		return fmt.Errorf("claim manual disc reread: %w", err)
	}
	if request != nil {
		return a.rereadDisc(ctx, *request)
	}
	paused, err := a.Ingestor.Store.GetDiscReadingPaused(ctx)
	if err != nil {
		return fmt.Errorf("check disc-reading pause: %w", err)
	}
	if paused {
		return nil
	}
	drives, err := a.Reader.ListDrives(ctx)
	if err != nil {
		return fmt.Errorf("list optical drives: %w", err)
	}
	drive := findDrive(drives, a.Drive)
	if drive == nil || !drive.MediaPresent {
		for key := range retryAfter {
			if strings.HasPrefix(key, strings.ToUpper(strings.TrimSpace(a.Drive))+":") {
				delete(retryAfter, key)
			}
		}
		return nil
	}
	if drive.MediaID == "" {
		drive.MediaID = fmt.Sprintf("%s:%s", strings.ToUpper(drive.ID), strings.ToLower(drive.VolumeName))
	}
	exists, err := a.Ingestor.Store.DiscKeyExists(ctx, drive.MediaID)
	if err != nil {
		return fmt.Errorf("check staged disc identity: %w", err)
	}
	var currentPreview store.DiscTitlePreviewRow
	previewErr := sql.ErrNoRows
	if exists {
		currentPreview, previewErr = a.Ingestor.Store.GetDiscTitlePreview(ctx, drive.MediaID)
		if previewErr != nil && !errors.Is(previewErr, sql.ErrNoRows) {
			return fmt.Errorf("load already-staged disc title preview: %w", previewErr)
		}
		if previewErr == nil && currentPreview.Status == "selected" {
			return a.ingestSelectedPreview(ctx, *drive, currentPreview)
		}
	}
	manualPreview, manualPreviewErr := a.Ingestor.Store.GetSelectedManualDiscTitlePreview(
		ctx, drive.ID, drive.MediaID)
	if manualPreviewErr != nil && !errors.Is(manualPreviewErr, sql.ErrNoRows) {
		return fmt.Errorf("load selected manual disc title preview: %w", manualPreviewErr)
	}
	if manualPreviewErr == nil {
		return a.ingestSelectedPreview(ctx, *drive, manualPreview)
	}
	if exists {
		if previewErr == nil && !currentPreview.MetadataOnly {
			if err := a.Ingestor.Store.DeleteDiscTitlePreview(ctx, drive.MediaID); err != nil {
				return fmt.Errorf("remove already-staged disc title preview: %w", err)
			}
		}
		if time.Now().Before(retryAfter[drive.MediaID]) {
			return nil
		}
		if err := a.Ingestor.ReidentifyStagedDisc(ctx, *drive); err != nil {
			a.logger().Warn("re-identify staged disc", "drive", drive.ID, "disc", drive.VolumeName, "err", err)
			retryAfter[drive.MediaID] = time.Now().Add(30 * time.Second)
			return nil
		}
		delete(retryAfter, drive.MediaID)
		if started, err := a.Ingestor.Store.BeginDiscRead(ctx, drive.MediaID, drive.ID, drive.VolumeName); err != nil {
			return fmt.Errorf("reconcile completed disc read: %w", err)
		} else if started {
			if err := a.Ingestor.Store.CompleteDiscRead(ctx, drive.MediaID, "unknown"); err != nil {
				return fmt.Errorf("mark reconciled disc read complete: %w", err)
			}
		}
		return nil
	}
	if time.Now().Before(retryAfter[drive.MediaID]) {
		return nil
	}
	mode, err := a.Ingestor.Store.GetDiscMode(ctx)
	if err != nil {
		return fmt.Errorf("load disc processing mode: %w", err)
	}
	paused, err = a.Ingestor.Store.GetDiscReadingPaused(ctx)
	if err != nil {
		return fmt.Errorf("recheck disc-reading pause: %w", err)
	}
	if paused {
		return nil
	}
	if mode == "selective" {
		preview, err := a.Ingestor.Store.GetDiscTitlePreview(ctx, drive.MediaID)
		if errors.Is(err, sql.ErrNoRows) {
			inspection, inspectErr := a.Reader.Inspect(ctx, *drive)
			if inspectErr != nil {
				a.logger().Error("automatic MakeMKV title inspection failed",
					"drive", drive.ID, "disc", drive.VolumeName, "err", inspectErr)
				retryAfter[drive.MediaID] = time.Now().Add(30 * time.Second)
				return nil
			}
			if err := ValidateMediaType(inspection.MediaType); err != nil {
				return fmt.Errorf("validate selective disc inspection: %w", err)
			}
			titlesJSON, err := json.Marshal(inspection.Titles)
			if err != nil {
				return fmt.Errorf("encode selective disc title metadata: %w", err)
			}
			recognitionJSON, identificationError, err := a.identifyTitlePreview(ctx, *drive, inspection)
			if err != nil {
				return fmt.Errorf("encode selective disc identification: %w", err)
			}
			if err := a.Ingestor.Store.SaveDiscTitlePreviewWithMetadata(
				ctx, drive.MediaID, drive.ID, inspection.VolumeName, inspection.MediaType,
				string(titlesJSON), recognitionJSON, identificationError, false,
			); err != nil && !errors.Is(err, store.ErrDiscTitlePreviewExists) {
				return fmt.Errorf("save selective disc title preview: %w", err)
			}
			a.logger().Info("disc title metadata ready for selection",
				"drive", drive.ID, "disc", inspection.VolumeName, "titles", len(inspection.Titles))
			delete(retryAfter, drive.MediaID)
			return nil
		}
		if err != nil {
			return fmt.Errorf("load selective disc title preview: %w", err)
		}
		if preview.Status != "selected" {
			return nil
		}
		return a.ingestSelectedPreview(ctx, *drive, preview)
	}
	started, err := a.Ingestor.Store.BeginDiscRead(ctx, drive.MediaID, drive.ID, drive.VolumeName)
	if err != nil {
		return fmt.Errorf("persist automatic disc read: %w", err)
	}
	if !started {
		return nil
	}
	inspection, err := a.Reader.Inspect(ctx, *drive)
	if err != nil {
		if failErr := a.Ingestor.Store.FailDiscRead(ctx, drive.MediaID, err.Error()); failErr != nil &&
			!errors.Is(failErr, store.ErrDiscReadNotActive) {
			return errors.Join(err, fmt.Errorf("persist disc inspection failure: %w", failErr))
		}
		a.logger().Error("automatic MakeMKV inspection failed",
			"drive", drive.ID, "disc", drive.VolumeName, "err", err)
		retryAfter[drive.MediaID] = time.Now().Add(30 * time.Second)
		return nil
	}
	ids, err := a.Ingestor.Ingest(ctx, *drive, mode, func(got, total int64) error {
		return a.Ingestor.Store.UpdateDiscReadProgress(ctx, drive.MediaID, inspection.MediaType, got, total)
	})
	if err != nil {
		if errors.Is(err, ErrDiscAlreadyStaged) {
			if completeErr := a.Ingestor.Store.CompleteDiscRead(ctx, drive.MediaID, inspection.MediaType); completeErr != nil {
				return fmt.Errorf("reconcile already staged disc read: %w", completeErr)
			}
			return nil
		}
		if errors.Is(err, store.ErrDiscReadStopped) {
			return nil
		}
		if !errors.Is(err, ErrDiscAlreadyStaged) {
			if failErr := a.Ingestor.Store.FailDiscRead(ctx, drive.MediaID, err.Error()); failErr != nil &&
				!errors.Is(failErr, store.ErrDiscReadNotActive) {
				return errors.Join(err, fmt.Errorf("persist disc read failure: %w", failErr))
			}
			a.logger().Error("automatic MakeMKV staging failed",
				"drive", drive.ID, "disc", drive.VolumeName, "err", err)
			retryAfter[drive.MediaID] = time.Now().Add(30 * time.Second)
		}
		return nil
	}
	if err := a.Ingestor.Store.CompleteDiscRead(ctx, drive.MediaID, inspection.MediaType); err != nil {
		return fmt.Errorf("persist completed disc read: %w", err)
	}
	delete(retryAfter, drive.MediaID)
	a.logger().Info("disc staged automatically",
		"drive", drive.ID, "disc", drive.VolumeName, "jobs", len(ids))
	return nil
}

func (a *AutomaticReader) rereadDisc(ctx context.Context, request store.DiscRereadRequest) error {
	fail := func(cause error, readStarted bool) error {
		active, statusErr := a.Ingestor.Store.IsDiscRereadActive(ctx, request.ID)
		if statusErr != nil {
			cause = errors.Join(cause, fmt.Errorf("check manual disc reread status: %w", statusErr))
		} else if !active || errors.Is(cause, store.ErrDiscReadStopped) {
			a.logger().Info("manual disc reread stopped",
				"drive", request.DriveID, "disc", request.VolumeName)
			return nil
		}
		if readStarted {
			if err := a.Ingestor.Store.FailDiscRead(ctx, request.DiscKey, cause.Error()); err != nil &&
				!errors.Is(err, store.ErrDiscReadNotActive) {
				cause = errors.Join(cause, fmt.Errorf("persist manual disc read failure: %w", err))
			}
		}
		if err := a.Ingestor.Store.FailDiscReread(ctx, request.ID, cause.Error()); err != nil {
			cause = errors.Join(cause, fmt.Errorf("persist manual reread failure: %w", err))
		}
		a.logger().Error("manual disc reread failed",
			"drive", request.DriveID, "disc", request.VolumeName, "err", cause)
		return nil
	}

	active, err := a.Ingestor.Store.IsDiscRereadActive(ctx, request.ID)
	if err != nil {
		return fmt.Errorf("check manual disc reread status: %w", err)
	}
	if !active {
		return nil
	}
	drives, err := a.Reader.ListDrives(ctx)
	if err != nil {
		return fail(fmt.Errorf("list optical drives: %w", err), false)
	}
	drive := findDrive(drives, request.DriveID)
	if drive == nil || !drive.MediaPresent {
		return fail(errors.New("requested disc is no longer present in the drive"), false)
	}
	if request.ExpectedMediaID != "" && drive.MediaID != request.ExpectedMediaID {
		return fail(errors.New("the disc in the drive changed after the reread was requested"), false)
	}
	if request.VolumeName != "" && !strings.EqualFold(drive.VolumeName, request.VolumeName) {
		return fail(errors.New("the disc label changed after the reread was requested"), false)
	}
	active, err = a.Ingestor.Store.IsDiscRereadActive(ctx, request.ID)
	if err != nil {
		return fmt.Errorf("recheck manual disc reread status: %w", err)
	}
	if !active {
		return nil
	}

	exists, err := a.Ingestor.Store.DiscKeyExists(ctx, request.DiscKey)
	if err != nil {
		return fmt.Errorf("check manual disc reread identity: %w", err)
	}
	if exists {
		if err := a.Ingestor.Store.CompleteDiscReread(ctx, request.ID); err != nil {
			return fmt.Errorf("complete previously staged disc reread: %w", err)
		}
		return nil
	}
	drive.MediaID = request.DiscKey
	mode, err := a.Ingestor.Store.GetDiscMode(ctx)
	if err != nil {
		return fail(fmt.Errorf("load disc processing mode: %w", err), false)
	}
	if request.RequestType == "metadata" || mode == "selective" {
		if err := a.rereadDiscMetadata(ctx, *drive, request); err != nil {
			return fail(err, false)
		}
		return nil
	}
	started, err := a.Ingestor.Store.BeginDiscRead(ctx, request.DiscKey, drive.ID, drive.VolumeName)
	if err != nil {
		return fail(fmt.Errorf("persist manual disc reread: %w", err), false)
	}
	if !started {
		return fail(errors.New("manual disc reread could not be started"), false)
	}
	inspection, err := a.Reader.Inspect(ctx, *drive)
	if err != nil {
		return fail(fmt.Errorf("inspect disc before rereading: %w", err), true)
	}
	if err := ValidateMediaType(inspection.MediaType); err != nil {
		return fail(err, true)
	}
	ids, err := a.Ingestor.Ingest(ctx, *drive, mode, func(got, total int64) error {
		return a.Ingestor.Store.UpdateDiscReadProgress(
			ctx, request.DiscKey, inspection.MediaType, got, total)
	})
	if err != nil {
		if errors.Is(err, ErrDiscAlreadyStaged) {
			if completeErr := a.Ingestor.Store.CompleteDiscRead(
				ctx, request.DiscKey, inspection.MediaType); completeErr != nil {
				return fail(fmt.Errorf("complete already staged manual disc read: %w", completeErr), true)
			}
		} else {
			return fail(fmt.Errorf("stage reread disc: %w", err), true)
		}
	} else if err := a.Ingestor.Store.CompleteDiscRead(
		ctx, request.DiscKey, inspection.MediaType); err != nil {
		return fail(fmt.Errorf("persist completed manual disc read: %w", err), true)
	}
	if err := a.Ingestor.Store.CompleteDiscReread(ctx, request.ID); err != nil {
		return fmt.Errorf("complete manual disc reread request: %w", err)
	}
	a.logger().Info("disc reread staged without replacing existing jobs",
		"drive", drive.ID, "disc", drive.VolumeName, "jobs", len(ids))
	return nil
}

func (a *AutomaticReader) rereadDiscMetadata(
	ctx context.Context,
	drive Drive,
	request store.DiscRereadRequest,
) error {
	inspection, err := a.Reader.Inspect(ctx, drive)
	if err != nil {
		return fmt.Errorf("inspect disc metadata: %w", err)
	}
	if err := ValidateMediaType(inspection.MediaType); err != nil {
		return fmt.Errorf("validate disc metadata: %w", err)
	}
	active, err := a.Ingestor.Store.IsDiscRereadActive(ctx, request.ID)
	if err != nil {
		return fmt.Errorf("check metadata reread status: %w", err)
	}
	if !active {
		return store.ErrDiscReadStopped
	}
	if strings.TrimSpace(inspection.VolumeName) == "" {
		inspection.VolumeName = drive.VolumeName
	}
	titlesJSON, err := json.Marshal(inspection.Titles)
	if err != nil {
		return fmt.Errorf("encode disc title metadata: %w", err)
	}
	recognitionJSON, identificationError, err := a.identifyTitlePreview(ctx, drive, inspection)
	if err != nil {
		return fmt.Errorf("encode disc playlist identification: %w", err)
	}
	active, err = a.Ingestor.Store.IsDiscRereadActive(ctx, request.ID)
	if err != nil {
		return fmt.Errorf("recheck metadata reread status: %w", err)
	}
	if !active {
		return store.ErrDiscReadStopped
	}
	if err := a.Ingestor.Store.SaveDiscTitlePreviewWithMetadata(
		ctx, request.DiscKey, drive.ID, inspection.VolumeName, inspection.MediaType,
		string(titlesJSON), recognitionJSON, identificationError, true,
	); err != nil {
		return fmt.Errorf("save metadata-only disc preview: %w", err)
	}
	if err := a.Ingestor.Store.DeleteFailedDiscRead(ctx, request.DiscKey); err != nil {
		return fmt.Errorf("remove interrupted partial disc-read status: %w", err)
	}
	if err := a.Ingestor.Store.CompleteDiscReread(ctx, request.ID); err != nil {
		return fmt.Errorf("complete metadata-only disc reread: %w", err)
	}
	a.logger().Info("disc metadata and playlist refreshed without staging title files",
		"drive", drive.ID, "disc", inspection.VolumeName, "titles", len(inspection.Titles))
	return nil
}

func (a *AutomaticReader) identifyTitlePreview(
	ctx context.Context,
	drive Drive,
	inspection ReadResult,
) (string, string, error) {
	recognition := make(map[string]Identification)
	identificationError := ""
	if a.Ingestor.Identifier != nil {
		results, err := a.Ingestor.Identifier.Identify(ctx, drive, inspection)
		if err != nil {
			identificationError = err.Error()
			a.logger().Warn("TheDiscDB/playlist identification failed",
				"drive", drive.ID, "disc", inspection.VolumeName, "err", err)
		} else if results != nil {
			recognition = results
		}
	}
	encoded, err := json.Marshal(recognition)
	if err != nil {
		return "", identificationError, err
	}
	return string(encoded), identificationError, nil
}

func (a *AutomaticReader) ingestSelectedPreview(
	ctx context.Context,
	drive Drive,
	preview store.DiscTitlePreviewRow,
) error {
	paused, err := a.Ingestor.Store.GetDiscReadingPaused(ctx)
	if err != nil {
		return fmt.Errorf("recheck disc-reading pause before selected read: %w", err)
	}
	if paused {
		return nil
	}
	var titleIDs []string
	if err := json.Unmarshal([]byte(preview.SelectedJSON), &titleIDs); err != nil {
		return fmt.Errorf("decode selected disc titles: %w", err)
	}
	if len(titleIDs) == 0 {
		return errors.New("selected disc title preview contains no titles")
	}
	claimed, err := a.Ingestor.Store.ClaimDiscTitlePreview(ctx, preview.DiscKey)
	if err != nil {
		return fmt.Errorf("claim selected disc title preview: %w", err)
	}
	if !claimed {
		return nil
	}
	if err := a.Ingestor.Store.DeleteDiscTitlePreviewsForDriveExcept(
		ctx, preview.DriveID, preview.DiscKey); err != nil {
		if resetErr := a.Ingestor.Store.ResetDiscTitlePreview(ctx, preview.DiscKey, err.Error()); resetErr != nil {
			return errors.Join(
				fmt.Errorf("remove superseded disc title previews: %w", err),
				fmt.Errorf("reset selected disc title preview: %w", resetErr),
			)
		}
		return fmt.Errorf("remove superseded disc title previews: %w", err)
	}
	readDiscKey := preview.DiscKey
	exists, err := a.Ingestor.Store.DiscKeyExists(ctx, readDiscKey)
	if err != nil {
		if resetErr := a.Ingestor.Store.ResetDiscTitlePreview(ctx, preview.DiscKey, err.Error()); resetErr != nil {
			return errors.Join(
				fmt.Errorf("check selected disc identity: %w", err),
				fmt.Errorf("reset selected disc title preview: %w", resetErr),
			)
		}
		return fmt.Errorf("check selected disc identity: %w", err)
	}
	if exists {
		readDiscKey = fmt.Sprintf("%s:SELECTED:%d", preview.DiscKey, time.Now().UnixNano())
	}
	drive.MediaID = readDiscKey
	started, err := a.Ingestor.Store.BeginDiscRead(ctx, readDiscKey, drive.ID, preview.VolumeName)
	if err != nil {
		if resetErr := a.Ingestor.Store.ResetDiscTitlePreview(ctx, preview.DiscKey, err.Error()); resetErr != nil {
			return errors.Join(
				fmt.Errorf("persist selected disc read: %w", err),
				fmt.Errorf("reset selected disc title preview: %w", resetErr),
			)
		}
		return fmt.Errorf("persist selected disc read: %w", err)
	}
	if !started {
		if err := a.Ingestor.Store.ResetDiscTitlePreview(ctx, preview.DiscKey, ""); err != nil {
			return fmt.Errorf("release selected disc title preview: %w", err)
		}
		return nil
	}
	ids, err := a.Ingestor.IngestSelectedWithRecognition(
		ctx, drive, "quick", titleIDs, preview.RecognitionJSON,
		func(got, total int64) error {
			return a.Ingestor.Store.UpdateDiscReadProgress(
				ctx, readDiscKey, preview.MediaType, got, total)
		},
	)
	if err != nil {
		if errors.Is(err, ErrDiscAlreadyStaged) {
			if completeErr := a.Ingestor.Store.CompleteDiscRead(ctx, readDiscKey, preview.MediaType); completeErr != nil {
				return fmt.Errorf("complete duplicate selected disc read: %w", completeErr)
			}
			if err := a.Ingestor.Store.DeleteDiscTitlePreview(ctx, preview.DiscKey); err != nil {
				return fmt.Errorf("remove duplicate selected disc preview: %w", err)
			}
			return nil
		}
		if failErr := a.Ingestor.Store.FailDiscRead(ctx, readDiscKey, err.Error()); failErr != nil &&
			!errors.Is(failErr, store.ErrDiscReadNotActive) {
			return errors.Join(err, fmt.Errorf("persist selected disc read failure: %w", failErr))
		}
		if resetErr := a.Ingestor.Store.ResetDiscTitlePreview(ctx, preview.DiscKey, err.Error()); resetErr != nil {
			return errors.Join(err, fmt.Errorf("reset failed disc title selection: %w", resetErr))
		}
		a.logger().Error("selected MakeMKV staging failed",
			"drive", drive.ID, "disc", preview.VolumeName, "err", err)
		return nil
	}
	if err := a.Ingestor.Store.CompleteDiscRead(ctx, readDiscKey, preview.MediaType); err != nil {
		return fmt.Errorf("persist completed selected disc read: %w", err)
	}
	if err := a.Ingestor.Store.DeleteDiscTitlePreview(ctx, preview.DiscKey); err != nil {
		return fmt.Errorf("remove completed disc title preview: %w", err)
	}
	a.logger().Info("selected disc titles staged automatically",
		"drive", drive.ID, "disc", preview.VolumeName, "jobs", len(ids))
	return nil
}

func findDrive(drives []Drive, configured string) *Drive {
	configured = strings.TrimRight(strings.TrimSpace(configured), `\/`)
	for index := range drives {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(drives[index].ID), `\/`), configured) {
			return &drives[index]
		}
	}
	return nil
}

func (a *AutomaticReader) logger() *slog.Logger {
	if a.Logger != nil {
		return a.Logger
	}
	return slog.Default()
}
