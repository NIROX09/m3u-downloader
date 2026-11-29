package disc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/remux"
	"github.com/Thiritin/m3u-downloader/internal/store"
)

type Processor interface {
	Process(ctx context.Context, source, destination string) error
}

type ProcessorFunc func(ctx context.Context, source, destination string) error

func (fn ProcessorFunc) Process(ctx context.Context, source, destination string) error {
	return fn(ctx, source, destination)
}

type FFmpegProcessor struct{}

func (FFmpegProcessor) Process(ctx context.Context, source, destination string) error {
	if err := remux.EnsureFFmpeg(); err != nil {
		return err
	}
	return remux.ToMKV(ctx, source, destination)
}

type Worker struct {
	Store            *store.Store
	MoviesDir        string
	SeriesDir        string
	Processor        Processor
	DestinationCheck func(kind string) error
	PollInterval     time.Duration
	Logger           *slog.Logger
}

func (w *Worker) log() *slog.Logger {
	if w.Logger != nil {
		return w.Logger
	}
	return slog.Default()
}

func (w *Worker) Run(ctx context.Context) error {
	if w.Store == nil {
		return errors.New("disc worker store is required")
	}
	requeued, err := w.Store.RequeueInterruptedDiscJobs(ctx)
	if err != nil {
		return fmt.Errorf("recover interrupted disc jobs: %w", err)
	}
	if requeued > 0 {
		w.log().Info("requeued interrupted disc jobs", "count", requeued)
	}
	interval := w.PollInterval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if err := w.ProcessOne(ctx); err != nil && !errors.Is(err, context.Canceled) {
			w.log().Error("process disc job", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (w *Worker) ProcessOne(ctx context.Context) error {
	if w.Store == nil {
		return errors.New("disc worker store is required")
	}
	job, err := w.Store.ClaimNextDiscJob(ctx)
	if err != nil {
		return fmt.Errorf("claim disc job: %w", err)
	}
	if job == nil {
		return nil
	}
	return w.processClaimed(ctx, *job)
}

func (w *Worker) processClaimed(parent context.Context, job store.DiscJobRow) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go w.watchCancellation(parent, ctx, cancel, job.ID)

	err := w.process(ctx, job)
	status, statusErr := w.Store.GetDiscJobStatus(parent, job.ID)
	if statusErr == nil && status != "active" {
		return nil
	}
	if parent.Err() != nil {
		requeueCtx, requeueCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer requeueCancel()
		return w.Store.RequeueDiscJob(requeueCtx, job.ID, "worker stopped before processing completed")
	}
	if err != nil {
		failErr := w.Store.FailDiscJob(parent, job.ID, err.Error())
		if failErr != nil && !errors.Is(failErr, store.ErrDiscJobNotEditable) {
			return fmt.Errorf("processing failed (%v), then marking failed: %w", err, failErr)
		}
		return err
	}
	if err := w.Store.CompleteDiscJob(parent, job.ID); err != nil {
		failErr := w.Store.FailDiscJob(parent, job.ID, err.Error())
		if failErr != nil && !errors.Is(failErr, store.ErrDiscJobNotEditable) {
			return fmt.Errorf("complete disc job (%v), then mark failed: %w", err, failErr)
		}
		return err
	}
	if err := os.Remove(job.SourcePath); err != nil {
		w.log().Warn("could not remove staged source after successful transfer", "path", job.SourcePath, "err", err)
	}
	if err := os.Remove(job.SourcePath + ".processed.mkv"); err != nil {
		w.log().Warn("could not remove local processed source after successful transfer",
			"path", job.SourcePath+".processed.mkv", "err", err)
	}
	return nil
}

func (w *Worker) watchCancellation(
	ctx context.Context,
	jobCtx context.Context,
	cancel context.CancelFunc,
	jobID int64,
) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-jobCtx.Done():
			return
		case <-ticker.C:
			status, err := w.Store.GetDiscJobStatus(ctx, jobID)
			if err != nil {
				w.log().Warn("check disc job cancellation", "id", jobID, "err", err)
				continue
			}
			if status != "active" {
				cancel()
				return
			}
		}
	}
}

func (w *Worker) process(ctx context.Context, job store.DiscJobRow) error {
	if job.ItemType == "unknown" || job.DestPath == "" {
		return errors.New("disc job requires a saved media mapping")
	}
	sourceInfo, err := os.Stat(job.SourcePath)
	if err != nil {
		return fmt.Errorf("staged source unavailable: %w", err)
	}
	if !sourceInfo.Mode().IsRegular() || sourceInfo.Size() <= 0 {
		return errors.New("staged source must be a non-empty regular file")
	}
	root, libraryKind, err := w.destinationRoot(job)
	if err != nil {
		return err
	}
	if err := ensureWithinRoot(root, job.DestPath); err != nil {
		return err
	}
	if w.DestinationCheck != nil {
		if err := w.DestinationCheck(libraryKind); err != nil {
			return fmt.Errorf("destination unavailable: %w", err)
		}
	} else {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			if err == nil {
				err = errors.New("destination root is not a directory")
			}
			return fmt.Errorf("destination unavailable: %w", err)
		}
	}

	processedPath := job.SourcePath + ".processed.mkv"
	processedInfo, statErr := os.Stat(processedPath)
	hasProcessedFile := statErr == nil && processedInfo.Mode().IsRegular() && processedInfo.Size() > 0
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect local remux output: %w", statErr)
	}
	if !hasProcessedFile {
		if statErr == nil {
			if err := os.Remove(processedPath); err != nil {
				return fmt.Errorf("remove invalid local remux output: %w", err)
			}
		}
		if err := w.Store.SetDiscJobPhase(ctx, job.ID, "remux"); err != nil {
			return err
		}
		processor := w.Processor
		if processor == nil {
			processor = FFmpegProcessor{}
		}
		partial := processedPath + ".part"
		_ = os.Remove(partial)
		if err := processor.Process(ctx, job.SourcePath, partial); err != nil {
			_ = os.Remove(partial)
			return fmt.Errorf("remux staged source: %w", err)
		}
		info, err := os.Stat(partial)
		if err != nil {
			return fmt.Errorf("verify remux output: %w", err)
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 {
			_ = os.Remove(partial)
			return errors.New("remux produced an empty or non-regular file")
		}
		if err := os.Rename(partial, processedPath); err != nil {
			_ = os.Remove(partial)
			return fmt.Errorf("publish remux output: %w", err)
		}
	}

	if err := os.MkdirAll(filepath.Dir(job.DestPath), 0o755); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}
	destinationExists := false
	if destinationInfo, err := os.Lstat(job.DestPath); err == nil {
		if !destinationInfo.Mode().IsRegular() {
			return fmt.Errorf("destination exists but is not a regular file: %s", job.DestPath)
		}
		equal, compareErr := filesEqual(processedPath, job.DestPath)
		if compareErr != nil {
			return fmt.Errorf("inspect existing destination: %w", compareErr)
		}
		if !equal {
			return fmt.Errorf("destination already exists with different content: %s", job.DestPath)
		}
		destinationExists = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect destination: %w", err)
	}
	if err := w.Store.SetDiscJobPhase(ctx, job.ID, "transfer"); err != nil {
		return err
	}
	processedInfo, err = os.Stat(processedPath)
	if err != nil {
		return fmt.Errorf("processed file unavailable: %w", err)
	}
	if !destinationExists {
		if err := copyAtomic(ctx, processedPath, job.DestPath, processedInfo.Size(),
			func(got, total int64) error {
				return w.Store.UpdateDiscJobProgress(ctx, job.ID, got, total)
			}); err != nil {
			return fmt.Errorf("transfer remuxed file: %w", err)
		}
	}
	return nil
}

func (w *Worker) destinationRoot(job store.DiscJobRow) (string, string, error) {
	root := w.MoviesDir
	kind := "vod"
	if job.ItemType == "episode" || job.ItemType == "extra" && job.ExtraScope == "series" {
		root = w.SeriesDir
		kind = "episode"
	}
	if root == "" {
		return "", "", errors.New("destination library root is not configured")
	}
	return filepath.Clean(root), kind, nil
}

func ensureWithinRoot(root, destination string) error {
	relative, err := filepath.Rel(root, filepath.Clean(destination))
	if err != nil || relative == "." || filepath.IsAbs(relative) ||
		relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return errors.New("disc destination is outside its configured library root")
	}
	return nil
}

func copyAtomic(
	ctx context.Context,
	source,
	destination string,
	total int64,
	progress func(got, total int64) error,
) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	partial := destination + ".part"
	_ = os.Remove(partial)
	output, err := os.OpenFile(partial, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	writer := &progressWriter{writer: output, total: total, progress: progress}
	_, copyErr := io.Copy(writer, &cancellableReader{ctx: ctx, reader: input})
	if copyErr != nil {
		_ = output.Close()
		_ = os.Remove(partial)
		return copyErr
	}
	if writer.copied != total {
		_ = output.Close()
		_ = os.Remove(partial)
		return fmt.Errorf("copied %d bytes, expected %d", writer.copied, total)
	}
	if err := output.Sync(); err != nil {
		_ = output.Close()
		_ = os.Remove(partial)
		return err
	}
	if err := output.Close(); err != nil {
		_ = os.Remove(partial)
		return err
	}
	if err := os.Rename(partial, destination); err != nil {
		_ = os.Remove(partial)
		return err
	}
	return nil
}

func filesEqual(left, right string) (bool, error) {
	leftInfo, err := os.Stat(left)
	if err != nil {
		return false, err
	}
	rightInfo, err := os.Stat(right)
	if err != nil {
		return false, err
	}
	if leftInfo.Size() != rightInfo.Size() {
		return false, nil
	}
	leftFile, err := os.Open(left)
	if err != nil {
		return false, err
	}
	defer leftFile.Close()
	rightFile, err := os.Open(right)
	if err != nil {
		return false, err
	}
	defer rightFile.Close()
	leftHash := sha256.New()
	if _, err := io.Copy(leftHash, leftFile); err != nil {
		return false, err
	}
	rightHash := sha256.New()
	if _, err := io.Copy(rightHash, rightFile); err != nil {
		return false, err
	}
	return bytes.Equal(leftHash.Sum(nil), rightHash.Sum(nil)), nil
}

type cancellableReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *cancellableReader) Read(buffer []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	default:
		return r.reader.Read(buffer)
	}
}

type progressWriter struct {
	writer   io.Writer
	total    int64
	copied   int64
	lastSent int64
	progress func(got, total int64) error
}

func (w *progressWriter) Write(data []byte) (int, error) {
	n, err := w.writer.Write(data)
	w.copied += int64(n)
	if err == nil && w.progress != nil &&
		(w.copied-w.lastSent >= 16*1024*1024 || w.copied == w.total) {
		err = w.progress(w.copied, w.total)
		w.lastSent = w.copied
	}
	return n, err
}
