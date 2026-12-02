package tempcleanup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/store"
)

type Category string

const (
	Movies Category = "movies"
	Series Category = "series"
	Discs  Category = "discs"
)

type Cleaner struct {
	Store      *store.Store
	Roots      map[Category]string
	FinalRoots map[Category]string
}

type Result struct {
	Removed int `json:"removed"`
	Skipped int `json:"skipped"`
}

func (c *Cleaner) RetentionHours(ctx context.Context) (int, error) {
	if c.Store == nil {
		return 0, errors.New("temporary cleanup store is required")
	}
	return c.Store.GetTempCleanupRetentionHours(ctx)
}

func (c *Cleaner) SetRetentionHours(ctx context.Context, hours int) error {
	if c.Store == nil {
		return errors.New("temporary cleanup store is required")
	}
	return c.Store.SetTempCleanupRetentionHours(ctx, hours)
}

func (c *Cleaner) ClearNow(ctx context.Context, category Category) (Result, error) {
	return c.clean(ctx, category, time.Time{})
}

func (c *Cleaner) SweepExpired(ctx context.Context, now time.Time) (map[Category]Result, error) {
	hours, err := c.RetentionHours(ctx)
	if err != nil {
		return nil, fmt.Errorf("read temporary cleanup retention: %w", err)
	}
	if hours == 0 {
		return map[Category]Result{}, nil
	}
	cutoff := now.Add(-time.Duration(hours) * time.Hour)
	results := make(map[Category]Result, 3)
	for _, category := range []Category{Movies, Series, Discs} {
		if strings.TrimSpace(c.Roots[category]) == "" {
			continue
		}
		result, err := c.clean(ctx, category, cutoff)
		if err != nil {
			return results, err
		}
		results[category] = result
	}
	return results, nil
}

func (c *Cleaner) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := c.SweepExpired(ctx, time.Now()); err != nil {
			log.Printf("temporary folder cleanup failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Cleaner) clean(ctx context.Context, category Category, cutoff time.Time) (Result, error) {
	if c.Store == nil {
		return Result{}, errors.New("temporary cleanup store is required")
	}
	root := strings.TrimSpace(c.Roots[category])
	if root == "" {
		return Result{}, fmt.Errorf("temporary folder for %s is not configured", category)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return Result{}, fmt.Errorf("resolve %s temporary folder: %w", category, err)
	}
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return Result{}, nil
	}
	if err != nil {
		return Result{}, fmt.Errorf("inspect %s temporary folder: %w", category, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Result{}, fmt.Errorf("%s temporary path must be a real directory", category)
	}

	protected, err := c.protectedPaths(ctx, category)
	if err != nil {
		return Result{}, err
	}
	result := Result{}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("inspect temporary path %q: %w", path, walkErr)
		}
		if path == root {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			result.Skipped++
			return nil
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".reading-") {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			result.Skipped++
			return nil
		}
		if _, keep := protected[canonicalPath(path)]; keep {
			result.Skipped++
			return nil
		}
		if !cutoff.IsZero() {
			fileInfo, err := entry.Info()
			if err != nil {
				return fmt.Errorf("inspect temporary file %q: %w", path, err)
			}
			if !fileInfo.ModTime().Before(cutoff) {
				result.Skipped++
				return nil
			}
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove temporary file %q: %w", path, err)
		}
		result.Removed++
		return nil
	})
	if err != nil {
		return result, err
	}
	return result, nil
}

func (c *Cleaner) protectedPaths(ctx context.Context, category Category) (map[string]struct{}, error) {
	protected := make(map[string]struct{})
	protect := func(path string) {
		if strings.TrimSpace(path) == "" {
			return
		}
		protected[canonicalPath(path)] = struct{}{}
		for _, suffix := range []string{".part", ".raw", ".raw.part"} {
			protected[canonicalPath(path+suffix)] = struct{}{}
		}
	}
	if category == Discs {
		jobs, err := c.Store.ListDiscJobs(ctx)
		if err != nil {
			return nil, fmt.Errorf("list disc jobs protecting staged files: %w", err)
		}
		for _, job := range jobs {
			protect(job.ManifestPath)
			if job.Status == "active" || job.Status == "failed" ||
				job.Status == "pending" && !job.Excluded {
				protect(job.SourcePath)
			}
		}
		return protected, nil
	}
	jobs, err := c.Store.ListJobs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list download jobs protecting temporary files: %w", err)
	}
	for _, job := range jobs {
		if job.Status == "active" || job.Status == "pending" {
			protect(job.DestPath)
			tempRoot := strings.TrimSpace(c.Roots[category])
			finalRoot := strings.TrimSpace(c.FinalRoots[category])
			if tempRoot == "" || finalRoot == "" {
				continue
			}
			relative, err := filepath.Rel(finalRoot, job.DestPath)
			if err != nil || relative == "." || filepath.IsAbs(relative) ||
				relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				continue
			}
			tempPath := filepath.Join(tempRoot, relative) + ".processing"
			protect(tempPath)
			if job.Source == store.SourceMediathek {
				protect(filepath.Join(tempRoot, ".mediathek-jobs",
					fmt.Sprintf("%d", job.ID), filepath.Base(relative)+".processing"))
			}
		}
	}
	return protected, nil
}

func canonicalPath(path string) string {
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err == nil {
		path = absolute
	}
	return strings.ToLower(filepath.Clean(path))
}
