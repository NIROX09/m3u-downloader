package web

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Thiritin/m3u-downloader/internal/catalog"
	"github.com/Thiritin/m3u-downloader/internal/disc"
	"github.com/Thiritin/m3u-downloader/internal/mediathek"
	"github.com/Thiritin/m3u-downloader/internal/pause"
	"github.com/Thiritin/m3u-downloader/internal/plex"
	"github.com/Thiritin/m3u-downloader/internal/store"
	"github.com/Thiritin/m3u-downloader/internal/tempcleanup"
	"github.com/Thiritin/m3u-downloader/internal/xtream"
)

//go:embed frontend/*
var frontendFiles embed.FS

type Server struct {
	store            *store.Store
	xtream           *xtream.Client
	mediathek        *mediathek.Client
	mediathekSync    *mediathek.Synchronizer
	enqueueCfg       catalog.EnqueueConfig
	pauses           *pause.Controller
	discEnabled      bool
	discDrive        string
	discStaging      string
	discReader       disc.Reader
	episodeMatcher   EpisodeMatcher
	episodeMatchGate chan struct{}
	tempCleaner      *tempcleanup.Cleaner
	discReassignMu   sync.Mutex
}

type EpisodeMatcher interface {
	Match(context.Context, string, string, int) (disc.EpisodeMatchReport, error)
}

func (s *Server) SetDiscConfig(enabled bool, drive, stagingDir string) {
	s.discEnabled = enabled
	s.discDrive = drive
	s.discStaging = stagingDir
}

func (s *Server) SetEpisodeMatcher(matcher EpisodeMatcher) {
	s.episodeMatcher = matcher
	s.episodeMatchGate = make(chan struct{}, 1)
}

func (s *Server) SetDiscReader(reader disc.Reader) {
	if reader == nil {
		s.discReader = disc.UnavailableReader{}
		return
	}
	s.discReader = reader
}

func (s *Server) SetPauseController(controller *pause.Controller) {
	s.pauses = controller
}

func (s *Server) SetTempCleaner(cleaner *tempcleanup.Cleaner) {
	s.tempCleaner = cleaner
}

func (s *Server) SetMediathekClient(client *mediathek.Client) {
	s.mediathek = client
}

func (s *Server) SetMediathekSynchronizer(synchronizer *mediathek.Synchronizer) {
	s.mediathekSync = synchronizer
}

func (s *Server) handleDiscStatus(w http.ResponseWriter, r *http.Request) {
	mode, err := s.store.GetDiscMode(r.Context())
	if err != nil {
		http.Error(w, "disc mode unavailable", http.StatusInternalServerError)
		return
	}
	readingPaused, err := s.store.GetDiscReadingPaused(r.Context())
	if err != nil {
		http.Error(w, "disc reading pause status unavailable", http.StatusInternalServerError)
		return
	}
	jobs, err := s.store.ListDiscJobs(r.Context())
	if err != nil {
		http.Error(w, "disc jobs unavailable", http.StatusInternalServerError)
		return
	}
	readJobs, err := s.store.ListDiscReadJobs(r.Context())
	if err != nil {
		http.Error(w, "disc read jobs unavailable", http.StatusInternalServerError)
		return
	}
	rereadQueued, err := s.store.HasActiveDiscReread(r.Context(), s.discDrive)
	if err != nil {
		http.Error(w, "disc reread status unavailable", http.StatusInternalServerError)
		return
	}
	titlePreviews, err := s.store.ListDiscTitlePreviews(r.Context())
	if err != nil {
		http.Error(w, "disc title previews unavailable", http.StatusInternalServerError)
		return
	}
	publicJobs := make([]discJobResponse, 0, len(jobs))
	discNames := make(map[string]string, len(readJobs))
	for _, readJob := range readJobs {
		if name := strings.TrimSpace(readJob.VolumeName); name != "" {
			discNames[readJob.DiscKey] = name
		}
	}
	for _, job := range jobs {
		sourceFilename := ""
		if job.SourcePath != "" {
			sourceFilename = filepath.Base(job.SourcePath)
		}
		destinationFilename := ""
		if job.DestPath != "" {
			destinationFilename = filepath.Base(job.DestPath)
		}
		recognition := json.RawMessage(job.RecognitionJSON)
		if len(recognition) == 0 || !json.Valid(recognition) {
			recognition = json.RawMessage("null")
		}
		publicJobs = append(publicJobs, discJobResponse{
			DiscKey: job.DiscKey, DiscName: discNames[job.DiscKey],
			SourceFilename: sourceFilename, DestinationFilename: destinationFilename,
			ManifestAvailable:    discManifestAvailable(job.ManifestPath),
			ManifestReassignable: discJobManifestReassignable(job),
			ID:                   job.ID, MediaType: job.MediaType, Mode: job.Mode,
			ItemType: job.ItemType, Excluded: job.Excluded,
			Title: job.Title, ParentTitle: job.ParentTitle,
			ExtraScope: job.ExtraScope, ExtraCategory: job.ExtraCategory, Year: job.Year,
			SeriesTitle: job.SeriesTitle, SeasonNumber: job.SeasonNumber,
			Recognition:   recognition,
			EpisodeNumber: job.EpisodeNumber, Status: job.Status, Phase: job.Phase,
			ProgressBytes: job.ProgressBytes, TotalBytes: job.TotalBytes,
			LastError: job.LastError, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt,
		})
	}
	publicTitlePreviews := make([]discTitlePreviewResponse, 0, len(titlePreviews))
	for _, preview := range titlePreviews {
		var titles []disc.Title
		if err := json.Unmarshal([]byte(preview.TitlesJSON), &titles); err != nil {
			http.Error(w, "stored disc title metadata is invalid", http.StatusInternalServerError)
			return
		}
		var selectedIDs []string
		if err := json.Unmarshal([]byte(preview.SelectedJSON), &selectedIDs); err != nil {
			http.Error(w, "stored disc title selection is invalid", http.StatusInternalServerError)
			return
		}
		recognition := json.RawMessage(preview.RecognitionJSON)
		if len(recognition) == 0 || !json.Valid(recognition) {
			recognition = json.RawMessage("{}")
		}
		publicTitlePreviews = append(publicTitlePreviews, discTitlePreviewResponse{
			DiscKey: preview.DiscKey, DriveID: preview.DriveID, VolumeName: preview.VolumeName,
			MediaType: preview.MediaType, Titles: titles, Recognition: recognition,
			SelectedIDs: selectedIDs, MetadataOnly: preview.MetadataOnly,
			Status: preview.Status, LastError: preview.LastError,
		})
	}

	var stagingSpace *disc.StorageSpace
	stagingSpaceError := ""
	if strings.TrimSpace(s.discStaging) != "" {
		space, spaceErr := disc.StorageSpaceForPath(s.discStaging)
		if spaceErr != nil {
			log.Printf("disc staging space unavailable: %v", spaceErr)
			stagingSpaceError = "Staging-Speicherplatz konnte nicht geprüft werden."
		} else {
			stagingSpace = &space
		}
	}

	reader := s.discReader
	if reader == nil {
		reader = disc.UnavailableReader{}
	}
	state := "reader_error"
	message := "Disc-Laufwerk konnte nicht abgefragt werden."
	readerAvailable := false
	readyForNext := false
	drives, readerErr := reader.ListDrives(r.Context())
	if errors.Is(readerErr, disc.ErrReaderUnavailable) {
		state = "reader_unavailable"
		message = readerErr.Error()
	} else if readerErr != nil {
		message = readerErr.Error()
	} else if len(drives) == 0 {
		state = "no_drive"
		message = "Kein optisches Laufwerk erkannt."
	} else {
		readerAvailable = true
		hasMedia := false
		for _, drive := range drives {
			hasMedia = hasMedia || drive.MediaPresent
		}
		switch {
		case hasMedia:
			state = "media_detected"
			switch {
			case !s.discEnabled:
				message = "Disc erkannt; Disc-Verarbeitung ist deaktiviert."
			case s.discDrive == "" || s.discStaging == "":
				message = "Disc erkannt; Laufwerk und lokaler Staging-Ordner müssen konfiguriert werden."
			case mode == "selective":
				message = "Disc erkannt; Titelmetadaten und Größen werden vor dem Sichern angezeigt."
			default:
				message = "Disc erkannt; MakeMKV-Sicherung wird automatisch gestartet."
			}
		case !s.discEnabled:
			state = "disabled"
			message = "Optisches Laufwerk erkannt; Disc-Verarbeitung ist deaktiviert."
		case s.discDrive == "" || s.discStaging == "":
			state = "not_configured"
			message = "Laufwerk und lokaler Staging-Ordner müssen konfiguriert werden."
		default:
			state = "drive_detected"
			message = "Optisches Laufwerk erkannt; keine Disc eingelegt."
		}
		readyForNext = canReadNextDisc(
			s.discEnabled && s.discDrive != "" && s.discStaging != "",
			drives,
			jobs,
		)
		selectedMediaPresent := false
		for _, drive := range drives {
			if strings.EqualFold(drive.ID, s.discDrive) && drive.MediaPresent {
				selectedMediaPresent = true
				break
			}
		}
		if selectedMediaPresent {
			for _, readJob := range readJobs {
				if strings.EqualFold(readJob.DriveID, s.discDrive) && readJob.Status == "reading" {
					state = "reading"
					message = "MakeMKV analysiert die Disc-Metadaten."
					if readJob.Phase != "inspect" {
						message = "MakeMKV sichert die erkannte Disc lokal."
					}
					if readJob.TotalBytes > 0 && readJob.Phase != "inspect" {
						message = fmt.Sprintf("MakeMKV sichert die erkannte Disc lokal (%d%%).",
							readJob.ProgressBytes*100/readJob.TotalBytes)
					}
					break
				}
			}
			if state != "reading" {
				for _, readJob := range readJobs {
					if strings.EqualFold(readJob.DriveID, s.discDrive) && readJob.Status == "failed" {
						if readJob.Phase == "stopped" {
							state = "read_stopped"
							message = "Der Disc-Lesevorgang wurde gestoppt; automatisches Einlesen ist pausiert."
							break
						}
						state = "read_error"
						message = "Letzter MakeMKV-Leseversuch fehlgeschlagen: " + readJob.LastError
						break
					}
				}
			}
		}
	}
	writeJSON(w, map[string]any{
		"mode":                     mode,
		"reading_paused":           readingPaused,
		"configured":               s.discEnabled && s.discDrive != "" && s.discStaging != "",
		"configured_drive":         s.discDrive,
		"reread_queued":            rereadQueued,
		"reader_available":         readerAvailable,
		"drive_state":              state,
		"ready_for_next":           readyForNext,
		"message":                  message,
		"staging_space":            stagingSpace,
		"staging_space_error":      stagingSpaceError,
		"episode_match_configured": s.episodeMatcher != nil,
		"drives":                   drives,
		"jobs":                     publicJobs,
		"read_jobs":                readJobs,
		"title_previews":           publicTitlePreviews,
	})
}

func (s *Server) handleClearDiscHistory(w http.ResponseWriter, r *http.Request) {
	deleted, err := s.store.ClearDiscHistory(r.Context())
	if err != nil {
		http.Error(w, "disc history could not be cleared", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]int64{"deleted": deleted})
}

func (s *Server) handleDeleteCompletedDiscJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "disc job id must be a positive integer", http.StatusBadRequest)
		return
	}
	if err := s.store.DeleteCompletedDiscJob(r.Context(), id); err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.Error(w, "disc job not found", http.StatusNotFound)
		case errors.Is(err, store.ErrDiscJobNotDeletable):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			http.Error(w, fmt.Sprintf("delete disc job: %v", err), http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, map[string]any{"deleted": true, "job_id": id})
}

func canReadNextDisc(configured bool, drives []disc.Drive, jobs []store.DiscJobRow) bool {
	if !configured || len(drives) == 0 {
		return false
	}
	for _, drive := range drives {
		if drive.MediaPresent {
			return false
		}
	}
	for _, job := range jobs {
		if job.Mode == "quick" &&
			(job.Status == "pending" || job.Status == "active" || job.Status == "failed") {
			return false
		}
	}
	return true
}

type discJobResponse struct {
	DiscKey              string          `json:"disc_key"`
	DiscName             string          `json:"disc_name"`
	SourceFilename       string          `json:"source_filename"`
	DestinationFilename  string          `json:"destination_filename"`
	ManifestAvailable    bool            `json:"manifest_available"`
	ManifestReassignable bool            `json:"manifest_reassignable"`
	ID                   int64           `json:"id"`
	MediaType            string          `json:"media_type"`
	Mode                 string          `json:"mode"`
	ItemType             string          `json:"item_type"`
	Excluded             bool            `json:"excluded"`
	Title                string          `json:"title"`
	Year                 int             `json:"year"`
	SeriesTitle          string          `json:"series_title"`
	SeasonNumber         int             `json:"season_number"`
	EpisodeNumber        int             `json:"episode_number"`
	Recognition          json.RawMessage `json:"recognition"`
	ParentTitle          string          `json:"parent_title"`
	ExtraScope           string          `json:"extra_scope"`
	ExtraCategory        string          `json:"extra_category"`
	Status               string          `json:"status"`
	Phase                string          `json:"phase"`
	ProgressBytes        int64           `json:"progress_bytes"`
	TotalBytes           int64           `json:"total_bytes"`
	LastError            string          `json:"last_error"`
	CreatedAt            int64           `json:"created_at"`
	UpdatedAt            int64           `json:"updated_at"`
}

type discTitlePreviewResponse struct {
	DiscKey      string          `json:"disc_key"`
	DriveID      string          `json:"drive_id"`
	VolumeName   string          `json:"volume_name"`
	MediaType    string          `json:"media_type"`
	Titles       []disc.Title    `json:"titles"`
	Recognition  json.RawMessage `json:"recognition"`
	SelectedIDs  []string        `json:"selected_ids"`
	MetadataOnly bool            `json:"metadata_only"`
	Status       string          `json:"status"`
	LastError    string          `json:"last_error"`
}

type discManifestFileResponse struct {
	JobID            int64  `json:"job_id"`
	OriginalFilename string `json:"original_filename"`
	OriginalTitle    string `json:"original_title"`
	StagedFilename   string `json:"staged_filename"`
	CurrentLocation  string `json:"current_location"`
}

func discManifestAvailable(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func discJobManifestReassignable(job store.DiscJobRow) bool {
	if job.Status != "failed" || !discManifestAvailable(job.ManifestPath) {
		return false
	}
	manifest, err := disc.ReadDiscManifest(job.ManifestPath)
	if err != nil {
		return false
	}
	for _, file := range manifest.Files {
		if file.TransferStatus == "reassigning" &&
			sameDiscFilePath(file.CurrentLocation, job.SourcePath) {
			info, err := os.Lstat(file.CurrentLocation)
			return err == nil && info.Mode().IsRegular()
		}
	}
	return false
}

func sameDiscFilePath(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	leftAbs, leftErr := filepath.Abs(filepath.Clean(left))
	rightAbs, rightErr := filepath.Abs(filepath.Clean(right))
	return leftErr == nil && rightErr == nil && strings.EqualFold(leftAbs, rightAbs)
}

func (s *Server) loadTransferredDiscManifest(
	jobs []store.DiscJobRow,
	discKey string,
) (disc.DiscManifest, map[int64]disc.DiscManifestFile, error) {
	if strings.TrimSpace(s.discStaging) == "" {
		return disc.DiscManifest{}, nil, errors.New("Disc-Staging-Pfad ist nicht konfiguriert")
	}
	stagingRoot, err := filepath.Abs(s.discStaging)
	if err != nil {
		return disc.DiscManifest{}, nil, fmt.Errorf("Disc-Staging-Pfad ist ungültig: %w", err)
	}
	manifestPath := jobs[0].ManifestPath
	if manifestPath == "" {
		return disc.DiscManifest{}, nil, errors.New("Für diese übertragenen Dateien ist kein Disc-Manifest verfügbar")
	}
	for _, job := range jobs {
		if !sameDiscFilePath(job.ManifestPath, manifestPath) {
			return disc.DiscManifest{}, nil, errors.New("Disc-Jobs verweisen auf unterschiedliche Manifeste")
		}
	}
	manifestAbs, err := filepath.Abs(manifestPath)
	if err != nil {
		return disc.DiscManifest{}, nil, fmt.Errorf("Disc-Manifest-Pfad ist ungültig: %w", err)
	}
	relative, err := filepath.Rel(stagingRoot, manifestAbs)
	if err != nil || relative == "." || filepath.IsAbs(relative) ||
		relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return disc.DiscManifest{}, nil, errors.New("Disc-Manifest liegt außerhalb des konfigurierten Staging-Ordners")
	}
	info, err := os.Lstat(manifestAbs)
	if err != nil {
		return disc.DiscManifest{}, nil, fmt.Errorf("Disc-Manifest ist nicht verfügbar: %w", err)
	}
	if !info.Mode().IsRegular() {
		return disc.DiscManifest{}, nil, errors.New("Disc-Manifest ist keine reguläre Datei")
	}
	manifest, err := disc.ReadDiscManifest(manifestAbs)
	if err != nil {
		return disc.DiscManifest{}, nil, fmt.Errorf("Disc-Manifest kann nicht gelesen werden: %w", err)
	}
	if manifest.DiscKey != discKey {
		return disc.DiscManifest{}, nil, errors.New("Disc-Manifest gehört nicht zu diesem Disc-Schlüssel")
	}

	files := make(map[int64]disc.DiscManifestFile, len(jobs))
	for _, job := range jobs {
		expectedLocation := job.DestPath
		expectedStatus := "transferred"
		if job.Status == "failed" {
			expectedLocation = job.SourcePath
			expectedStatus = "reassigning"
		}
		var entry *disc.DiscManifestFile
		for index := range manifest.Files {
			if sameDiscFilePath(manifest.Files[index].CurrentLocation, expectedLocation) {
				if entry != nil {
					return disc.DiscManifest{}, nil, errors.New("Disc-Manifest enthält doppelte aktuelle Speicherorte")
				}
				entry = &manifest.Files[index]
			}
		}
		if entry == nil || entry.TransferStatus != expectedStatus ||
			!sameDiscFilePath(entry.CurrentLocation, expectedLocation) {
			return disc.DiscManifest{}, nil, fmt.Errorf("übertragene Datei %q ist im Disc-Manifest nicht auffindbar", filepath.Base(job.DestPath))
		}
		if !pathWithinDiscLibrary(s.enqueueCfg.MoviesDir, entry.CurrentLocation) &&
			!pathWithinDiscLibrary(s.enqueueCfg.SeriesDir, entry.CurrentLocation) {
			return disc.DiscManifest{}, nil, fmt.Errorf("aktueller Speicherort von %q liegt außerhalb der konfigurierten Medienbibliothek", filepath.Base(job.DestPath))
		}
		fileInfo, err := os.Lstat(entry.CurrentLocation)
		if err != nil {
			return disc.DiscManifest{}, nil, fmt.Errorf("übertragene Datei %q ist nicht verfügbar: %w", filepath.Base(job.DestPath), err)
		}
		if !fileInfo.Mode().IsRegular() || fileInfo.Size() <= 0 ||
			job.TotalBytes > 0 && fileInfo.Size() != job.TotalBytes {
			return disc.DiscManifest{}, nil, fmt.Errorf("übertragene Datei %q stimmt nicht mit den gespeicherten Metadaten überein", filepath.Base(job.DestPath))
		}
		files[job.ID] = *entry
	}
	return manifest, files, nil
}

func pathWithinDiscLibrary(root, filePath string) bool {
	rootAbs, rootErr := filepath.Abs(filepath.Clean(root))
	fileAbs, fileErr := filepath.Abs(filepath.Clean(filePath))
	if rootErr != nil || fileErr != nil {
		return false
	}
	relative, err := filepath.Rel(rootAbs, fileAbs)
	return err == nil && relative != "." && relative != ".." &&
		!filepath.IsAbs(relative) && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (s *Server) handleReReadTransferredDisc(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input struct {
		DiscKey string `json:"disc_key"`
	}
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	input.DiscKey = strings.TrimSpace(input.DiscKey)
	if input.DiscKey == "" {
		http.Error(w, "disc_key is required", http.StatusBadRequest)
		return
	}
	allJobs, err := s.store.ListDiscJobs(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list disc jobs: %v", err), http.StatusInternalServerError)
		return
	}
	jobs := make([]store.DiscJobRow, 0)
	for _, job := range allJobs {
		if job.DiscKey == input.DiscKey &&
			(job.Status == "completed" || discJobManifestReassignable(job)) {
			jobs = append(jobs, job)
		}
	}
	sortDiscJobsBySource(jobs)
	if len(jobs) == 0 {
		http.Error(w, "no completed files found for this disc", http.StatusConflict)
		return
	}
	manifest, files, err := s.loadTransferredDiscManifest(jobs, input.DiscKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	responseFiles := make([]discManifestFileResponse, 0, len(jobs))
	for _, job := range jobs {
		file := files[job.ID]
		responseFiles = append(responseFiles, discManifestFileResponse{
			JobID: job.ID, OriginalFilename: file.OriginalFilename,
			OriginalTitle: file.OriginalTitle, StagedFilename: file.StagedFilename,
			CurrentLocation: file.CurrentLocation,
		})
	}
	writeJSON(w, map[string]any{
		"disc_key": manifest.DiscKey, "drive_id": manifest.DriveID,
		"media_type": manifest.MediaType, "volume_name": manifest.VolumeName,
		"read_at": manifest.ReadAt, "files": responseFiles,
	})
}

func (s *Server) handleSetDiscMode(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if err := s.store.SetDiscMode(r.Context(), input.Mode); err != nil {
		if errors.Is(err, store.ErrInvalidDiscMode) {
			http.Error(w, err.Error(), http.StatusBadRequest)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, map[string]string{"mode": input.Mode})
}

func (s *Server) handleSelectDiscTitles(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input struct {
		DiscKey  string   `json:"disc_key"`
		TitleIDs []string `json:"title_ids"`
	}
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(input.DiscKey) == "" {
		http.Error(w, "disc_key is required", http.StatusBadRequest)
		return
	}
	if err := s.store.SelectDiscTitles(r.Context(), input.DiscKey, input.TitleIDs); err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.Error(w, "disc title preview not found", http.StatusNotFound)
		case errors.Is(err, store.ErrDiscTitlePreviewNotSelectable):
			http.Error(w, err.Error(), http.StatusConflict)
		case errors.Is(err, store.ErrInvalidDiscTitleSelection):
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			http.Error(w, "disc title selection could not be saved", http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, map[string]any{"disc_key": input.DiscKey, "selected": true})
}

func (s *Server) handleDiscReadingPause(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input struct {
		Paused *bool `json:"paused"`
	}
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if input.Paused == nil {
		http.Error(w, "paused is required", http.StatusBadRequest)
		return
	}
	if err := s.store.SetDiscReadingPaused(r.Context(), *input.Paused); err != nil {
		http.Error(w, "disc reading pause could not be saved", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"paused": *input.Paused})
}

func (s *Server) handleStopDiscReading(w http.ResponseWriter, r *http.Request) {
	if err := s.store.SetDiscReadingPaused(r.Context(), true); err != nil {
		http.Error(w, "disc reading pause could not be saved", http.StatusInternalServerError)
		return
	}
	stoppedReads, stoppedRequests, err := s.store.StopDiscReads(r.Context())
	if err != nil {
		http.Error(w, "active disc reads could not be stopped", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"paused": true, "stopped_reads": stoppedReads,
		"stopped_requests": stoppedRequests,
	})
}

func (s *Server) handleQueueDiscReread(w http.ResponseWriter, r *http.Request) {
	s.queueDiscReread(w, r, false)
}

func (s *Server) handleQueueDiscMetadataReread(w http.ResponseWriter, r *http.Request) {
	s.queueDiscReread(w, r, true)
}

func (s *Server) queueDiscReread(w http.ResponseWriter, r *http.Request, metadataOnly bool) {
	if !s.discEnabled || strings.TrimSpace(s.discDrive) == "" || strings.TrimSpace(s.discStaging) == "" {
		http.Error(w, "disc processing is not configured", http.StatusServiceUnavailable)
		return
	}
	reader := s.discReader
	if reader == nil {
		reader = disc.UnavailableReader{}
	}
	drives, err := reader.ListDrives(r.Context())
	if errors.Is(err, disc.ErrReaderUnavailable) {
		http.Error(w, "disc reader is unavailable", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		http.Error(w, "optical drive status is unavailable", http.StatusInternalServerError)
		return
	}
	var selected *disc.Drive
	configuredDrive := strings.TrimRight(strings.TrimSpace(s.discDrive), `\/`)
	for index := range drives {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(drives[index].ID), `\/`), configuredDrive) {
			selected = &drives[index]
			break
		}
	}
	if selected == nil || !selected.MediaPresent {
		http.Error(w, "no disc is present in the configured drive", http.StatusConflict)
		return
	}
	readJobs, err := s.store.ListDiscReadJobs(r.Context())
	if err != nil {
		http.Error(w, "disc read status is unavailable", http.StatusInternalServerError)
		return
	}
	for _, readJob := range readJobs {
		if strings.EqualFold(readJob.DriveID, s.discDrive) && readJob.Status == "reading" {
			http.Error(w, "a disc read is already in progress", http.StatusConflict)
			return
		}
	}
	var id int64
	if metadataOnly {
		id, err = s.store.QueueDiscMetadataReread(
			r.Context(), s.discDrive, selected.MediaID, selected.VolumeName)
	} else {
		id, err = s.store.QueueDiscReread(
			r.Context(), s.discDrive, selected.MediaID, selected.VolumeName)
	}
	if errors.Is(err, store.ErrDiscRereadAlreadyQueued) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, "disc reread could not be queued", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{"queued": true, "request_id": id})
}

type discMappingRequest struct {
	ItemType      string `json:"item_type"`
	Title         string `json:"title"`
	ParentTitle   string `json:"parent_title"`
	Year          int    `json:"year"`
	SeriesTitle   string `json:"series_title"`
	SeasonNumber  int    `json:"season_number"`
	EpisodeNumber int    `json:"episode_number"`
	ExtraCategory string `json:"extra_category"`
	ExtraScope    string `json:"extra_scope"`
}

type discGroupMappingRequest struct {
	DiscKey              string           `json:"disc_key"`
	JobIDs               []int64          `json:"job_ids"`
	ItemType             string           `json:"item_type"`
	Title                string           `json:"title"`
	Year                 int              `json:"year"`
	SeriesTitle          string           `json:"series_title"`
	SeasonNumber         *int             `json:"season_number"`
	EpisodeStart         int              `json:"episode_start"`
	EpisodeNumbers       map[int64]int    `json:"episode_numbers"`
	EpisodeTitles        map[int64]string `json:"episode_titles"`
	EpisodeRoles         map[int64]string `json:"episode_roles"`
	ExtraTitles          map[int64]string `json:"extra_titles"`
	ExtraCategories      map[int64]string `json:"extra_categories"`
	ExcludedJobIDs       []int64          `json:"excluded_job_ids"`
	EpisodeExtraCategory string           `json:"episode_extra_category"`
	PrimaryJobID         int64            `json:"primary_job_id"`
	ExtraCategory        string           `json:"extra_category"`
}

type episodeMatchRequest struct {
	DiscKey     string `json:"disc_key"`
	SeriesTitle string `json:"series_title"`
	Season      int    `json:"season_number"`
}

func (s *Server) handleEpisodeMatch(w http.ResponseWriter, r *http.Request) {
	if s.episodeMatcher == nil {
		http.Error(w, "EpisodeMatch ist nicht konfiguriert.", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input episodeMatchRequest
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		http.Error(w, "request must contain exactly one JSON object", http.StatusBadRequest)
		return
	}
	input.DiscKey = strings.TrimSpace(input.DiscKey)
	input.SeriesTitle = strings.TrimSpace(input.SeriesTitle)
	if input.DiscKey == "" || len(input.DiscKey) > 256 {
		http.Error(w, "disc_key is required", http.StatusBadRequest)
		return
	}
	if plex.Sanitize(input.SeriesTitle) == "" || len(input.SeriesTitle) > 200 {
		http.Error(w, "a valid series title is required", http.StatusBadRequest)
		return
	}
	if input.Season < 0 || input.Season > 999 {
		http.Error(w, "season_number must be between 0 and 999", http.StatusBadRequest)
		return
	}

	select {
	case s.episodeMatchGate <- struct{}{}:
		defer func() { <-s.episodeMatchGate }()
	default:
		http.Error(w, "Eine EpisodeMatch-Analyse läuft bereits.", http.StatusConflict)
		return
	}

	jobs, folder, err := s.episodeMatchJobs(r.Context(), input.DiscKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	report, err := s.episodeMatcher.Match(r.Context(), folder, input.SeriesTitle, input.Season)
	if err != nil {
		log.Printf("EpisodeMatch analysis failed for disc %q: %v", input.DiscKey, err)
		http.Error(w, fmt.Sprintf("EpisodeMatch-Analyse fehlgeschlagen: %v", err), http.StatusBadGateway)
		return
	}
	knownFiles := make(map[string]struct{}, len(jobs))
	for _, job := range jobs {
		knownFiles[strings.ToLower(filepath.Base(job.SourcePath))] = struct{}{}
	}
	for _, suggestion := range report.Entries {
		if _, exists := knownFiles[strings.ToLower(suggestion.File)]; !exists {
			http.Error(w, fmt.Sprintf("EpisodeMatch returned an unknown staged filename %q", suggestion.File), http.StatusBadGateway)
			return
		}
	}
	for _, unassigned := range report.Unassigned {
		if _, exists := knownFiles[strings.ToLower(unassigned.File)]; !exists {
			http.Error(w, fmt.Sprintf("EpisodeMatch returned an unknown staged filename %q", unassigned.File), http.StatusBadGateway)
			return
		}
	}
	writeJSON(w, map[string]any{
		"series": report.Series, "season": report.Season,
		"entries": report.Entries, "unassigned": report.Unassigned,
		"pillar_reports": report.PillarReports,
		"warnings":       report.Warnings,
		"message":        "Vorschläge prüfen und anschließend manuell speichern. Dateien werden nicht umbenannt oder getaggt.",
	})
}

func (s *Server) episodeMatchJobs(ctx context.Context, discKey string) ([]store.DiscJobRow, string, error) {
	if strings.TrimSpace(s.discStaging) == "" {
		return nil, "", errors.New("Disc-Staging-Pfad ist nicht konfiguriert.")
	}
	root, err := filepath.Abs(s.discStaging)
	if err != nil {
		return nil, "", fmt.Errorf("resolve disc staging root: %w", err)
	}
	rootInfo, err := os.Lstat(root)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, "", errors.New("Disc-Staging-Pfad ist nicht verfügbar.")
	}
	allJobs, err := s.store.ListDiscJobs(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("list disc jobs: %w", err)
	}
	jobs := make([]store.DiscJobRow, 0)
	for _, job := range allJobs {
		if job.DiscKey == discKey && job.Status == "pending" && job.Phase == "staged" {
			jobs = append(jobs, job)
		}
	}
	if len(jobs) == 0 {
		return nil, "", store.ErrDiscJobNotEditable
	}
	folder := ""
	expectedFiles := make(map[string]struct{}, len(jobs))
	for _, job := range jobs {
		if !filepath.IsAbs(job.SourcePath) || !strings.EqualFold(filepath.Ext(job.SourcePath), ".mkv") {
			return nil, "", errors.New("gestagte Disc-Datei hat einen ungültigen Quellpfad.")
		}
		source, err := filepath.Abs(job.SourcePath)
		if err != nil {
			return nil, "", fmt.Errorf("resolve staged disc file: %w", err)
		}
		relative, err := filepath.Rel(root, source)
		if err != nil || relative == "." || relative == ".." ||
			strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
			return nil, "", errors.New("gestagte Disc-Datei liegt außerhalb des konfigurierten Staging-Pfads.")
		}
		info, err := os.Lstat(source)
		if err != nil || !info.Mode().IsRegular() {
			return nil, "", errors.New("gestagte Disc-Datei ist nicht als reguläre Datei verfügbar.")
		}
		jobFolder := filepath.Dir(source)
		if folder == "" {
			folder = jobFolder
		} else if !strings.EqualFold(folder, jobFolder) {
			return nil, "", errors.New("Dateien derselben Disc liegen nicht im selben Staging-Ordner.")
		}
		expectedFiles[strings.ToLower(filepath.Base(source))] = struct{}{}
	}
	if len(expectedFiles) != len(jobs) {
		return nil, "", errors.New("disc jobs contain duplicate staged filenames.")
	}
	folderInfo, err := os.Lstat(folder)
	if err != nil || !folderInfo.IsDir() || folderInfo.Mode()&os.ModeSymlink != 0 {
		return nil, "", errors.New("Disc-Staging-Ordner ist nicht verfügbar.")
	}

	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, "", fmt.Errorf("read staged disc folder: %w", err)
	}
	foundFiles := make(map[string]struct{}, len(expectedFiles))
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".mkv") {
			continue
		}
		filePath := filepath.Join(folder, entry.Name())
		info, err := os.Lstat(filePath)
		if err != nil || !info.Mode().IsRegular() {
			return nil, "", fmt.Errorf("staged MKV %q is not a regular file", entry.Name())
		}
		name := strings.ToLower(entry.Name())
		if _, exists := expectedFiles[name]; !exists {
			return nil, "", fmt.Errorf("staging folder contains an MKV not associated with this disc: %q", entry.Name())
		}
		foundFiles[name] = struct{}{}
	}
	if len(foundFiles) != len(expectedFiles) {
		return nil, "", errors.New("EpisodeMatch could not verify every staged file for this disc.")
	}
	return jobs, folder, nil
}

func (s *Server) handleMapDiscJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid disc job id", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input discMappingRequest
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	var destPath string
	mapping := store.DiscJobMapping{
		ItemType: input.ItemType, Title: strings.TrimSpace(input.Title),
		ParentTitle: strings.TrimSpace(input.ParentTitle), Year: input.Year,
		SeriesTitle:  strings.TrimSpace(input.SeriesTitle),
		SeasonNumber: input.SeasonNumber, EpisodeNumber: input.EpisodeNumber,
		ExtraScope: input.ExtraScope, ExtraCategory: input.ExtraCategory,
	}
	switch input.ItemType {
	case "movie":
		if s.enqueueCfg.MoviesDir == "" {
			http.Error(w, "movie library path is not configured", http.StatusConflict)
			return
		}
		if plex.Sanitize(mapping.Title) == "" {
			http.Error(w, "movie title is invalid", http.StatusBadRequest)
			return
		}
		destPath = plex.MoviePath(s.enqueueCfg.MoviesDir, mapping.Title, mapping.Year)
	case "episode":
		if s.enqueueCfg.SeriesDir == "" {
			http.Error(w, "series library path is not configured", http.StatusConflict)
			return
		}
		if plex.Sanitize(mapping.SeriesTitle) == "" || mapping.SeasonNumber < 0 || mapping.EpisodeNumber < 1 {
			http.Error(w, "episode mapping requires series, non-negative season, and positive episode", http.StatusBadRequest)
			return
		}
		destPath = plex.EpisodePath(s.enqueueCfg.SeriesDir, mapping.SeriesTitle,
			mapping.SeasonNumber, mapping.EpisodeNumber)
	case "extra":
		if input.ExtraCategory == "" {
			http.Error(w, "extra_category is required", http.StatusBadRequest)
			return
		}
		switch input.ExtraScope {
		case "movie":
			if plex.Sanitize(mapping.ParentTitle) == "" {
				http.Error(w, "movie extra requires a valid parent_title", http.StatusBadRequest)
				return
			}
			if s.enqueueCfg.MoviesDir == "" {
				http.Error(w, "movie library path is not configured", http.StatusConflict)
				return
			}
			destPath, err = plex.MovieExtraPath(s.enqueueCfg.MoviesDir, mapping.ParentTitle,
				mapping.Year, mapping.Title, input.ExtraCategory)
		case "series":
			if plex.Sanitize(mapping.SeriesTitle) == "" || mapping.SeasonNumber < 0 {
				http.Error(w, "series extra requires a valid series and non-negative season", http.StatusBadRequest)
				return
			}
			if s.enqueueCfg.SeriesDir == "" {
				http.Error(w, "series library path is not configured", http.StatusConflict)
				return
			}
			if mapping.EpisodeNumber > 0 {
				destPath, err = plex.EpisodeExtraPath(s.enqueueCfg.SeriesDir,
					mapping.SeriesTitle, mapping.SeasonNumber, mapping.EpisodeNumber,
					input.ExtraCategory)
			} else {
				destPath, err = plex.SeriesExtraPath(s.enqueueCfg.SeriesDir,
					mapping.SeriesTitle, mapping.SeasonNumber, mapping.Title,
					input.ExtraCategory)
			}
		default:
			http.Error(w, "extra_scope must be movie or series", http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	default:
		http.Error(w, "item_type must be movie, episode, or extra", http.StatusBadRequest)
		return
	}
	mapping.DestPath = destPath
	if err := s.store.MapDiscJob(r.Context(), id, mapping); err != nil {
		if errors.Is(err, store.ErrDiscJobNotEditable) {
			http.Error(w, err.Error(), http.StatusConflict)
		} else {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	writeJSON(w, map[string]any{"updated": true, "job_id": id})
}

func (s *Server) handleMapDiscGroup(w http.ResponseWriter, r *http.Request) {
	s.handleDiscGroupMapping(w, r, false)
}

func (s *Server) handleReassignTransferredDisc(w http.ResponseWriter, r *http.Request) {
	s.discReassignMu.Lock()
	defer s.discReassignMu.Unlock()
	s.handleDiscGroupMapping(w, r, true)
}

func (s *Server) handleDiscGroupMapping(w http.ResponseWriter, r *http.Request, reassignment bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input discGroupMappingRequest
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	input.DiscKey = strings.TrimSpace(input.DiscKey)
	if input.DiscKey == "" {
		http.Error(w, "disc_key is required", http.StatusBadRequest)
		return
	}
	if reassignment && input.ItemType == "exclude" {
		http.Error(w, "transferred files cannot be excluded without deleting their existing files", http.StatusBadRequest)
		return
	}

	allJobs, err := s.store.ListDiscJobs(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list disc jobs: %v", err), http.StatusInternalServerError)
		return
	}
	jobs := make([]store.DiscJobRow, 0)
	for _, job := range allJobs {
		editable := job.Status == "pending" && job.Phase == "staged"
		if reassignment {
			editable = job.Status == "completed" || discJobManifestReassignable(job)
		}
		if job.DiscKey == input.DiscKey && editable {
			jobs = append(jobs, job)
		}
	}
	sortDiscJobsBySource(jobs)
	if len(jobs) == 0 {
		http.Error(w, store.ErrDiscJobNotEditable.Error(), http.StatusConflict)
		return
	}
	if reassignment {
		requestedIDs := make(map[int64]struct{}, len(input.JobIDs))
		for _, id := range input.JobIDs {
			if id < 1 {
				http.Error(w, "job_ids must contain positive job IDs", http.StatusBadRequest)
				return
			}
			if _, duplicate := requestedIDs[id]; duplicate {
				http.Error(w, "job_ids must not contain duplicates", http.StatusBadRequest)
				return
			}
			requestedIDs[id] = struct{}{}
		}
		if len(requestedIDs) != len(jobs) {
			http.Error(w, "transferred disc files changed while the mapping form was open; re-read the manifest", http.StatusConflict)
			return
		}
		for _, job := range jobs {
			if _, ok := requestedIDs[job.ID]; !ok {
				http.Error(w, "transferred disc files changed while the mapping form was open; re-read the manifest", http.StatusConflict)
				return
			}
		}
	}

	var manifest disc.DiscManifest
	var manifestFiles map[int64]disc.DiscManifestFile
	if reassignment {
		manifest, manifestFiles, err = s.loadTransferredDiscManifest(jobs, input.DiscKey)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		mappingJobs := append([]store.DiscJobRow(nil), jobs...)
		for index := range mappingJobs {
			file := manifestFiles[mappingJobs[index].ID]
			mappingJobs[index].SourcePath = file.OriginalFilename
		}
		jobs = mappingJobs
	}

	updates := make([]store.DiscJobMappingUpdate, 0, len(jobs))
	excluded := make(map[int64]struct{}, len(input.ExcludedJobIDs))
	jobIDs := make(map[int64]struct{}, len(jobs))
	for _, job := range jobs {
		jobIDs[job.ID] = struct{}{}
	}
	for _, id := range input.ExcludedJobIDs {
		if id < 1 {
			http.Error(w, "excluded_job_ids must contain positive job IDs", http.StatusBadRequest)
			return
		}
		if _, ok := jobIDs[id]; !ok {
			http.Error(w, "excluded_job_ids must identify staged files from this disc", http.StatusBadRequest)
			return
		}
		excluded[id] = struct{}{}
	}
	if input.ItemType == "exclude" {
		for _, job := range jobs {
			updates = append(updates, store.DiscJobMappingUpdate{
				ID: job.ID, Mapping: store.DiscJobMapping{ItemType: "unknown", Excluded: true},
			})
		}
		if err := s.store.MapDiscJobs(r.Context(), updates); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"updated": true, "disc_key": input.DiscKey, "jobs": len(updates)})
		return
	}
	switch input.ItemType {
	case "movie":
		input.Title = strings.TrimSpace(input.Title)
		if plex.Sanitize(input.Title) == "" || input.Year < 0 {
			http.Error(w, "movie mapping requires a valid title and non-negative year", http.StatusBadRequest)
			return
		}
		primaryJobID := input.PrimaryJobID
		if primaryJobID == 0 {
			primaryJobID = jobs[0].ID
		}
		primaryFound := false
		for _, job := range jobs {
			primaryFound = primaryFound || job.ID == primaryJobID
		}
		if !primaryFound {
			http.Error(w, "primary_job_id must identify a staged file from this disc", http.StatusBadRequest)
			return
		}
		if _, skip := excluded[primaryJobID]; skip {
			http.Error(w, "primary movie file cannot be excluded; choose another primary file", http.StatusBadRequest)
			return
		}
		groupCategory := strings.TrimSpace(input.ExtraCategory)
		for index, job := range jobs {
			if _, skip := excluded[job.ID]; skip {
				updates = append(updates, store.DiscJobMappingUpdate{
					ID: job.ID, Mapping: store.DiscJobMapping{ItemType: "unknown", Excluded: true},
				})
				continue
			}
			extraTitle, suggestedCategory, err := discMovieExtraDefaults(job)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if title := strings.TrimSpace(input.ExtraTitles[job.ID]); title != "" {
				extraTitle = title
			}
			category := strings.TrimSpace(input.ExtraCategories[job.ID])
			if category == "" {
				switch {
				case input.ExtraCategories != nil:
					category = suggestedCategory
				case groupCategory != "":
					category = groupCategory
				default:
					category = suggestedCategory
				}
			}
			mapping := store.DiscJobMapping{
				ItemType: "extra", Title: extraTitle,
				ParentTitle: input.Title, ExtraScope: "movie", ExtraCategory: category, Year: input.Year,
			}
			if job.ID == primaryJobID {
				mapping = store.DiscJobMapping{
					ItemType: "movie", Title: input.Title, Year: input.Year,
				}
			} else if plex.Sanitize(mapping.Title) == "" {
				mapping.Title = fmt.Sprintf("Bonus %02d", index+1)
			}
			mapping.DestPath, err = discMovieDestination(s.enqueueCfg.MoviesDir, mapping)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			updates = append(updates, store.DiscJobMappingUpdate{ID: job.ID, Mapping: mapping})
		}
	case "episode":
		input.SeriesTitle = strings.TrimSpace(input.SeriesTitle)
		if plex.Sanitize(input.SeriesTitle) == "" ||
			(input.SeasonNumber != nil && *input.SeasonNumber < 0) || input.EpisodeStart < 0 {
			http.Error(w, "series mapping requires a valid series, non-negative season, and episode start", http.StatusBadRequest)
			return
		}
		seasonNumber := 0
		if input.SeasonNumber != nil {
			seasonNumber = *input.SeasonNumber
		} else {
			var seasonKnown bool
			seasonNumber, seasonKnown = inferDiscSeasonNumber(jobs)
			if !seasonKnown {
				http.Error(w, "season number is not explicit in the filenames; provide a season number", http.StatusBadRequest)
				return
			}
		}
		if s.enqueueCfg.SeriesDir == "" {
			http.Error(w, "series library path is not configured", http.StatusConflict)
			return
		}
		episodeJobs := make([]store.DiscJobRow, 0, len(jobs))
		episodeRoles := make(map[int64]string, len(jobs))
		for _, job := range jobs {
			role := "episode"
			if len(input.EpisodeRoles) > 0 {
				role = input.EpisodeRoles[job.ID]
			}
			if role != "episode" && role != "extra" && role != "skip" {
				http.Error(w, "every series file must be identified as an episode, extra, or excluded", http.StatusBadRequest)
				return
			}
			episodeRoles[job.ID] = role
			if role == "episode" {
				episodeJobs = append(episodeJobs, job)
			} else if role == "skip" {
				excluded[job.ID] = struct{}{}
			}
		}
		episodeNumbers := make([]int, len(episodeJobs))
		if input.EpisodeStart > 0 {
			for index := range episodeNumbers {
				if input.EpisodeStart > 999999-index {
					http.Error(w, "episode numbering exceeds the supported range", http.StatusBadRequest)
					return
				}
				episodeNumbers[index] = input.EpisodeStart + index
			}
		} else if len(input.EpisodeNumbers) > 0 {
			seenEpisodes := make(map[int]struct{}, len(episodeJobs))
			for index, job := range episodeJobs {
				number, exists := input.EpisodeNumbers[job.ID]
				if !exists || number < 1 || number > 999999 {
					http.Error(w, "every file requires an explicit positive episode number", http.StatusBadRequest)
					return
				}
				if _, exists := seenEpisodes[number]; exists {
					http.Error(w, "episode numbers must be unique for a disc", http.StatusBadRequest)
					return
				}
				seenEpisodes[number] = struct{}{}
				episodeNumbers[index] = number
			}
		} else {
			episodeNumbers = inferDiscEpisodeNumbers(episodeJobs)
		}
		if len(episodeNumbers) != len(episodeJobs) {
			http.Error(w, "episode numbers are not explicit in the filenames; provide a confirmed episode start or enter each episode number", http.StatusBadRequest)
			return
		}
		episodeIndex := 0
		for _, job := range jobs {
			if _, skip := excluded[job.ID]; skip {
				updates = append(updates, store.DiscJobMappingUpdate{
					ID: job.ID, Mapping: store.DiscJobMapping{ItemType: "unknown", Excluded: true},
				})
				continue
			}
			mapping := store.DiscJobMapping{}
			if episodeRoles[job.ID] == "extra" {
				title := strings.TrimSpace(input.EpisodeTitles[job.ID])
				if title == "" {
					title = strings.TrimSuffix(filepath.Base(job.SourcePath), filepath.Ext(job.SourcePath))
				}
				category := strings.TrimSpace(input.EpisodeExtraCategory)
				if category == "" {
					category = "featurette"
				}
				mapping = store.DiscJobMapping{
					ItemType: "extra", Title: title, ExtraScope: "series",
					ExtraCategory: category, SeriesTitle: input.SeriesTitle,
					SeasonNumber: seasonNumber,
				}
				mapping.DestPath, err = plex.SeriesExtraPath(
					s.enqueueCfg.SeriesDir, input.SeriesTitle, seasonNumber, title, category,
				)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				updates = append(updates, store.DiscJobMappingUpdate{ID: job.ID, Mapping: mapping})
				continue
			}
			episodeNumber := episodeNumbers[episodeIndex]
			episodeIndex++
			if episodeNumber < 1 || episodeNumber > 999999 {
				http.Error(w, "episode numbering exceeds the supported range", http.StatusBadRequest)
				return
			}
			mapping = store.DiscJobMapping{
				ItemType: "episode", Title: strings.TrimSpace(input.EpisodeTitles[job.ID]),
				SeriesTitle: input.SeriesTitle, SeasonNumber: seasonNumber,
				EpisodeNumber: episodeNumber,
				DestPath:      plex.EpisodePath(s.enqueueCfg.SeriesDir, input.SeriesTitle, seasonNumber, episodeNumber),
			}
			updates = append(updates, store.DiscJobMappingUpdate{ID: job.ID, Mapping: mapping})
		}
	default:
		http.Error(w, "item_type must be movie, episode, or exclude", http.StatusBadRequest)
		return
	}
	if reassignment {
		completedUpdates := make([]store.CompletedDiscJobMappingUpdate, 0, len(updates))
		manifestUpdates := make([]disc.DiscManifestMappingUpdate, 0, len(updates))
		for _, update := range updates {
			if update.Mapping.Excluded {
				http.Error(w, "transferred files cannot be excluded without deleting their existing files", http.StatusBadRequest)
				return
			}
			file := manifestFiles[update.ID]
			requeue := !sameDiscFilePath(update.Mapping.DestPath, file.CurrentLocation)
			completedUpdates = append(completedUpdates, store.CompletedDiscJobMappingUpdate{
				ID: update.ID, Mapping: update.Mapping, TransferSourcePath: file.CurrentLocation,
				Requeue: requeue,
			})
			manifestUpdates = append(manifestUpdates, disc.DiscManifestMappingUpdate{
				CurrentLocation: file.CurrentLocation, Mapping: update.Mapping, Reassigning: requeue,
			})
		}
		if err := disc.UpdateDiscManifestMappings(jobs[0].ManifestPath, manifestUpdates); err != nil {
			http.Error(w, fmt.Sprintf("update disc manifest: %v", err), http.StatusInternalServerError)
			return
		}
		if err := s.store.ReassignDiscJobs(r.Context(), completedUpdates); err != nil {
			if restoreErr := disc.WriteDiscManifest(jobs[0].ManifestPath, manifest); restoreErr != nil {
				http.Error(w, fmt.Sprintf("save reassignment: %v; restore disc manifest: %v", err, restoreErr), http.StatusInternalServerError)
				return
			}
			if errors.Is(err, store.ErrDiscJobNotEditable) {
				http.Error(w, err.Error(), http.StatusConflict)
			} else {
				http.Error(w, err.Error(), http.StatusBadRequest)
			}
			return
		}
	} else if err := s.store.MapDiscJobs(r.Context(), updates); err != nil {
		if errors.Is(err, store.ErrDiscJobNotEditable) {
			http.Error(w, err.Error(), http.StatusConflict)
		} else {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	response := map[string]any{"updated": true, "disc_key": input.DiscKey, "jobs": len(updates)}
	if reassignment {
		response["reassigned"] = true
	}
	writeJSON(w, response)
}

func discMovieDestination(root string, mapping store.DiscJobMapping) (string, error) {
	if root == "" {
		return "", errors.New("movie library path is not configured")
	}
	if mapping.ItemType == "movie" {
		return plex.MoviePath(root, mapping.Title, mapping.Year), nil
	}
	return plex.MovieExtraPath(
		root, mapping.ParentTitle, mapping.Year, mapping.Title, mapping.ExtraCategory,
	)
}

func discMovieExtraDefaults(job store.DiscJobRow) (string, string, error) {
	title := strings.TrimSuffix(filepath.Base(job.SourcePath), filepath.Ext(job.SourcePath))
	category := "featurette"
	if job.RecognitionJSON == "" {
		return title, category, nil
	}
	var recognition disc.Identification
	if err := json.Unmarshal([]byte(job.RecognitionJSON), &recognition); err != nil {
		return "", "", fmt.Errorf("decode recognition for disc job %d: %w", job.ID, err)
	}
	if recognition.Confidence == "high" && recognition.ItemType == "extra" {
		if name := strings.TrimSpace(recognition.Title); name != "" {
			title = name
		}
		if suggested := strings.TrimSpace(recognition.ExtraCategory); suggested != "" {
			category = suggested
		}
	}
	return title, category, nil
}

func sortDiscJobsBySource(jobs []store.DiscJobRow) {
	allHaveTitleIndex := len(jobs) > 0
	for _, job := range jobs {
		if _, ok := discMakeMKVTitleIndex(job.SourcePath); !ok {
			allHaveTitleIndex = false
			break
		}
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		if allHaveTitleIndex {
			leftIndex, _ := discMakeMKVTitleIndex(jobs[i].SourcePath)
			rightIndex, _ := discMakeMKVTitleIndex(jobs[j].SourcePath)
			if leftIndex != rightIndex {
				return leftIndex < rightIndex
			}
		}
		left := strings.ToLower(filepath.Base(jobs[i].SourcePath))
		right := strings.ToLower(filepath.Base(jobs[j].SourcePath))
		if order := compareNaturalFilename(left, right); order != 0 {
			return order < 0
		}
		return jobs[i].ID < jobs[j].ID
	})
}

func compareNaturalFilename(left, right string) int {
	for i, j := 0, 0; i < len(left) && j < len(right); {
		leftDigit := left[i] >= '0' && left[i] <= '9'
		rightDigit := right[j] >= '0' && right[j] <= '9'
		if leftDigit && rightDigit {
			leftEnd, rightEnd := i, j
			for leftEnd < len(left) && left[leftEnd] >= '0' && left[leftEnd] <= '9' {
				leftEnd++
			}
			for rightEnd < len(right) && right[rightEnd] >= '0' && right[rightEnd] <= '9' {
				rightEnd++
			}
			leftSignificant, rightSignificant := i, j
			for leftSignificant < leftEnd && left[leftSignificant] == '0' {
				leftSignificant++
			}
			for rightSignificant < rightEnd && right[rightSignificant] == '0' {
				rightSignificant++
			}
			leftLength := leftEnd - leftSignificant
			rightLength := rightEnd - rightSignificant
			if leftLength != rightLength {
				if leftLength < rightLength {
					return -1
				}
				return 1
			}
			if leftNumber, rightNumber := left[leftSignificant:leftEnd], right[rightSignificant:rightEnd]; leftNumber != rightNumber {
				if leftNumber < rightNumber {
					return -1
				}
				return 1
			}
			i, j = leftEnd, rightEnd
			continue
		}
		if left[i] != right[j] {
			if left[i] < right[j] {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	if len(left) < len(right) {
		return -1
	}
	if len(left) > len(right) {
		return 1
	}
	return 0
}

var discSeasonEpisodePattern = regexp.MustCompile(`(?i)(?:^|[ ._-])s([0-9]{1,3})e([0-9]{1,4})(?:$|[ ._-])`)
var discMakeMKVTitlePattern = regexp.MustCompile(`(?i)_t([0-9]+)$`)
var discEpisodeLabelPattern = regexp.MustCompile(`(?i)(?:^|[ ._-])(?:episode|ep)[ ._-]*([0-9]{1,4})(?:$|[ ._-])`)

func discMakeMKVTitleIndex(filename string) (int, bool) {
	stem := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	match := discMakeMKVTitlePattern.FindStringSubmatch(stem)
	if len(match) != 2 {
		return 0, false
	}
	index, err := strconv.Atoi(match[1])
	return index, err == nil
}

func discEpisodeNumber(filename string) (int, bool) {
	filename = strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	if match := discSeasonEpisodePattern.FindStringSubmatch(filename); len(match) == 3 {
		value, err := strconv.Atoi(match[2])
		if err == nil {
			return value, true
		}
	}
	if match := discEpisodeLabelPattern.FindStringSubmatch(filename); len(match) == 2 {
		value, err := strconv.Atoi(match[1])
		if err == nil {
			return value, true
		}
	}
	return 0, false
}

func inferDiscSeasonNumber(jobs []store.DiscJobRow) (int, bool) {
	if len(jobs) == 0 {
		return 0, false
	}
	var season int
	for index, job := range jobs {
		filename := strings.TrimSuffix(filepath.Base(job.SourcePath), filepath.Ext(job.SourcePath))
		match := discSeasonEpisodePattern.FindStringSubmatch(filename)
		if len(match) != 3 {
			return 0, false
		}
		value, err := strconv.Atoi(match[1])
		if err != nil || value < 0 {
			return 0, false
		}
		if index == 0 {
			season = value
		} else if value != season {
			return 0, false
		}
	}
	return season, true
}

func inferDiscEpisodeNumbers(jobs []store.DiscJobRow) []int {
	numbers := make([]int, len(jobs))
	seen := make(map[int]struct{}, len(jobs))
	allNumbered := len(jobs) > 0
	for index, job := range jobs {
		value, ok := discEpisodeNumber(job.SourcePath)
		if !ok || value < 1 || value > 999999 {
			allNumbered = false
			break
		}
		if _, exists := seen[value]; exists {
			allNumbered = false
			break
		}
		seen[value] = struct{}{}
		numbers[index] = value
	}
	if allNumbered {
		return numbers
	}
	return nil
}

func (s *Server) handleCancelDiscJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid disc job id", http.StatusBadRequest)
		return
	}
	if err := s.store.CancelDiscJob(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrDiscJobNotEditable) {
			http.Error(w, err.Error(), http.StatusConflict)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, map[string]any{"cancelled": true, "job_id": id})
}

func (s *Server) handleRetryDiscJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid disc job id", http.StatusBadRequest)
		return
	}
	if err := s.store.RetryDiscJob(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrDiscJobNotRetryable) {
			http.Error(w, err.Error(), http.StatusConflict)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, map[string]any{"retried": true, "job_id": id})
}

func (s *Server) handleListPauses(w http.ResponseWriter, r *http.Request) {
	rules, state, err := s.pauses.List(r.Context(), time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"rules": rules, "state": state})
}

func (s *Server) handleCreatePause(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input pause.RuleInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	rule, err := s.pauses.Create(r.Context(), input, time.Now())
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, pause.ErrInvalidRule) {
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, map[string]any{"rule": rule})
}

func (s *Server) handleDeletePause(w http.ResponseWriter, r *http.Request) {
	id, err := pause.ParseID(r.PathValue("id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.pauses.Delete(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "pause rule not found", http.StatusNotFound)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, map[string]any{"deleted": true})
}

func (s *Server) handleTempCleanupSettings(w http.ResponseWriter, r *http.Request) {
	if s.tempCleaner == nil {
		http.Error(w, "temporary cleanup is not configured", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		hours, err := s.tempCleaner.RetentionHours(r.Context())
		if err != nil {
			http.Error(w, fmt.Sprintf("load temporary cleanup setting: %v", err), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{
			"retention_hours": hours,
			"folders": map[string]bool{
				string(tempcleanup.Movies): strings.TrimSpace(s.tempCleaner.Roots[tempcleanup.Movies]) != "",
				string(tempcleanup.Series): strings.TrimSpace(s.tempCleaner.Roots[tempcleanup.Series]) != "",
				string(tempcleanup.Discs):  strings.TrimSpace(s.tempCleaner.Roots[tempcleanup.Discs]) != "",
			},
		})
	case http.MethodPatch:
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var input struct {
			RetentionHours int `json:"retention_hours"`
		}
		if err := decoder.Decode(&input); err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
		if input.RetentionHours < 0 || input.RetentionHours > 87600 {
			http.Error(w, "retention_hours must be between 0 and 87600", http.StatusBadRequest)
			return
		}
		if err := s.tempCleaner.SetRetentionHours(r.Context(), input.RetentionHours); err != nil {
			http.Error(w, fmt.Sprintf("save temporary cleanup setting: %v", err), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"retention_hours": input.RetentionHours})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleClearTempFolder(w http.ResponseWriter, r *http.Request) {
	if s.tempCleaner == nil {
		http.Error(w, "temporary cleanup is not configured", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input struct {
		Category string `json:"category"`
	}
	if err := decoder.Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	category := tempcleanup.Category(strings.TrimSpace(input.Category))
	if category != tempcleanup.Movies && category != tempcleanup.Series && category != tempcleanup.Discs {
		http.Error(w, "category must be movies, series, or discs", http.StatusBadRequest)
		return
	}
	result, err := s.tempCleaner.ClearNow(r.Context(), category)
	if err != nil {
		http.Error(w, fmt.Sprintf("clear temporary folder: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"category": category, "removed": result.Removed, "skipped": result.Skipped,
	})
}

func New(st *store.Store, xc *xtream.Client, cfg catalog.EnqueueConfig) *Server {
	return &Server{
		store:      st,
		xtream:     xc,
		enqueueCfg: cfg,
		pauses:     pause.New(st.DB()),
		discReader: disc.UnavailableReader{},
	}
}

func (s *Server) ListenAndServe(addr string) error {
	frontend, err := fs.Sub(frontendFiles, "frontend")
	if err != nil {
		return fmt.Errorf("load frontend: %w", err)
	}

	handler, err := s.Handler(frontend)
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Printf("Weboberfläche erreichbar unter http://%s", addr)

	err = server.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (s *Server) Handler(frontend fs.FS) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/dashboard", s.handleDashboard)
	mux.HandleFunc("GET /api/discs", s.handleDiscStatus)
	mux.HandleFunc("POST /api/discs/mode", s.handleSetDiscMode)
	mux.HandleFunc("POST /api/discs/reading-pause", s.handleDiscReadingPause)
	mux.HandleFunc("POST /api/discs/stop", s.handleStopDiscReading)
	mux.HandleFunc("POST /api/discs/reread", s.handleQueueDiscReread)
	mux.HandleFunc("POST /api/discs/title-selection", s.handleSelectDiscTitles)
	mux.HandleFunc("POST /api/discs/transferred/re-read", s.handleReReadTransferredDisc)
	mux.HandleFunc("POST /api/discs/metadata-reread", s.handleQueueDiscMetadataReread)
	mux.HandleFunc("DELETE /api/discs/history", s.handleClearDiscHistory)
	mux.HandleFunc("DELETE /api/discs/jobs/{id}", s.handleDeleteCompletedDiscJob)
	mux.HandleFunc("PATCH /api/discs/mapping", s.handleMapDiscGroup)
	mux.HandleFunc("PATCH /api/discs/transferred/mapping", s.handleReassignTransferredDisc)
	mux.HandleFunc("POST /api/discs/episode-match", s.handleEpisodeMatch)
	mux.HandleFunc("PATCH /api/discs/jobs/{id}/mapping", s.handleMapDiscJob)
	mux.HandleFunc("POST /api/discs/jobs/{id}/cancel", s.handleCancelDiscJob)
	mux.HandleFunc("POST /api/discs/jobs/{id}/retry", s.handleRetryDiscJob)
	mux.HandleFunc("GET /api/categories", s.handleCategories)
	mux.HandleFunc("GET /api/catalog", s.handleCatalog)
	mux.HandleFunc("GET /api/movie", s.handleMovie)
	mux.HandleFunc("GET /api/cover/movie", s.handleMovieCover)
	mux.HandleFunc("GET /api/series", s.handleSeries)
	mux.HandleFunc("GET /api/episodes", s.handleEpisodes)
	mux.HandleFunc("GET /api/mediathek/search", s.handleMediathekSearch)
	mux.HandleFunc("GET /api/mediathek/items", s.handleMediathekItems)
	mux.HandleFunc("GET /api/mediathek/series", s.handleMediathekSeries)
	mux.HandleFunc("POST /api/mediathek/series/queue", s.handleQueueMediathekSeries)
	mux.HandleFunc("DELETE /api/mediathek/queue/season", s.handleRemoveMediathekSeasonQueue)
	mux.HandleFunc("DELETE /api/mediathek/queue/series", s.handleRemoveMediathekSeriesQueue)
	mux.HandleFunc("POST /api/mediathek/items/{id}/classification", s.handleClassifyMediathekItem)
	mux.HandleFunc("POST /api/mediathek/queue", s.handleQueueMediathekItem)
	mux.HandleFunc("GET /api/mediathek/subscriptions", s.handleListMediathekSubscriptions)
	mux.HandleFunc("POST /api/mediathek/subscriptions", s.handleCreateMediathekSubscription)
	mux.HandleFunc("DELETE /api/mediathek/subscriptions/{id}", s.handleDeleteMediathekSubscription)
	mux.HandleFunc("POST /api/mediathek/sync", s.handleSyncMediathekSubscriptions)
	mux.HandleFunc("GET /api/queue/movie", s.handleMovieQueueStatus)
	mux.HandleFunc("POST /api/queue/movie", s.handleQueueMovie)
	mux.HandleFunc("DELETE /api/queue/movie", s.handleRemoveMovieFromQueue)
	mux.HandleFunc("GET /api/queue/episode", s.handleEpisodeQueueStatus)
	mux.HandleFunc("POST /api/queue/episode", s.handleQueueEpisode)
	mux.HandleFunc("DELETE /api/queue/episode", s.handleRemoveEpisodeFromQueue)
	mux.HandleFunc("GET /api/queue/season", s.handleSeasonQueueStatus)
	mux.HandleFunc("POST /api/queue/season", s.handleQueueSeason)
	mux.HandleFunc("DELETE /api/queue/season", s.handleRemoveSeasonFromQueue)
	mux.HandleFunc("GET /api/queue/series", s.handleSeriesQueueStatus)
	mux.HandleFunc("POST /api/queue/series", s.handleQueueSeries)
	mux.HandleFunc("DELETE /api/queue/series", s.handleRemoveSeriesFromQueue)
	mux.HandleFunc("GET /api/jobs", s.handleListJobs)
	mux.HandleFunc("DELETE /api/jobs/completed", s.handleDeleteCompletedJobs)
	mux.HandleFunc("POST /api/jobs/{id}/retry", s.handleRetryJob)
	mux.HandleFunc("POST /api/jobs/{id}/request-redownload", s.handleRequestMediathekJobRedownload)
	mux.HandleFunc("POST /api/jobs/{id}/confirm-redownload", s.handleConfirmMediathekRedownload)
	mux.HandleFunc("POST /api/jobs/{id}/cancel", s.handleCancelJob)
	mux.HandleFunc("DELETE /api/jobs/{id}", s.handleDeleteJob)
	mux.HandleFunc("POST /api/queue/reorder", s.handleReorderQueue)
	mux.HandleFunc("GET /api/pauses", s.handleListPauses)
	mux.HandleFunc("POST /api/pauses", s.handleCreatePause)
	mux.HandleFunc("DELETE /api/pauses/{id}", s.handleDeletePause)
	mux.HandleFunc("GET /api/temp-cleanup", s.handleTempCleanupSettings)
	mux.HandleFunc("PATCH /api/temp-cleanup", s.handleTempCleanupSettings)
	mux.HandleFunc("POST /api/temp-cleanup/clear", s.handleClearTempFolder)

	mux.Handle("GET /", http.FileServer(http.FS(frontend)))
	return mux, nil
}

func (s *Server) handleMediathekSearch(w http.ResponseWriter, r *http.Request) {
	if s.mediathek == nil {
		http.Error(w, "MediathekViewWeb integration is disabled", http.StatusServiceUnavailable)
		return
	}
	query := r.URL.Query()
	size := 50
	if raw := query.Get("size"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 1000 {
			http.Error(w, "size must be between 1 and 1000", http.StatusBadRequest)
			return
		}
		size = value
	}
	offset := 0
	if raw := query.Get("offset"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			http.Error(w, "offset must be a non-negative integer", http.StatusBadRequest)
			return
		}
		offset = value
	}

	terms := make([]mediathek.QueryTerm, 0, 2)
	if text := strings.TrimSpace(query.Get("q")); text != "" {
		terms = append(terms, mediathek.QueryTerm{
			Fields: []string{"topic", "title"},
			Query:  text,
		})
	}
	if channel := strings.TrimSpace(query.Get("channel")); channel != "" {
		terms = append(terms, mediathek.QueryTerm{
			Fields: []string{"channel"},
			Query:  channel,
		})
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	response, err := searchMediathekResults(ctx, s.mediathek, mediathek.SearchQuery{
		Queries: terms,
		Size:    size,
		Offset:  offset,
	})
	if err != nil {
		var apiErr *mediathek.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusServiceUnavailable {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		} else {
			http.Error(w, err.Error(), http.StatusBadGateway)
		}
		return
	}

	items := make([]store.MediathekItemRow, 0, len(response.Results))
	for _, result := range response.Results {
		if mediathek.IsAudioDescription(result.Title) {
			continue
		}
		items = append(items, store.MediathekItemRow{
			ExternalKey: result.ExternalKey,
			ContentType: string(result.ContentType),
			Channel:     result.Channel,
			Topic:       result.Topic,
			Title:       result.Title,
			Description: result.Description,
			Timestamp:   result.Timestamp,
			Duration:    result.Duration,
			Size:        result.Size,
			VideoHDURL:  result.VideoHDURL,
			VideoURL:    result.VideoURL,
			VideoLowURL: result.VideoLowURL,
			WebsiteURL:  result.WebsiteURL,
			SubtitleURL: result.SubtitleURL,
			RawMetadata: string(result.RawMetadata),
		})
	}
	if err := s.store.UpsertMediathekItems(ctx, items); err != nil {
		http.Error(w, fmt.Sprintf("persist MediathekViewWeb results: %v", err), http.StatusInternalServerError)
		return
	}
	storedItems := make([]store.MediathekItemRow, 0, len(items))
	for _, item := range items {
		stored, err := s.store.GetMediathekItemByExternalKey(ctx, item.ExternalKey)
		if err != nil {
			http.Error(w, fmt.Sprintf("load MediathekViewWeb result: %v", err), http.StatusInternalServerError)
			return
		}
		if stored == nil {
			http.Error(w, "persisted MediathekViewWeb result was not found", http.StatusInternalServerError)
			return
		}
		if err := s.enrichMediathekItem(ctx, stored, false); err != nil {
			http.Error(w, fmt.Sprintf("classify MediathekViewWeb result: %v", err), http.StatusInternalServerError)
			return
		}
		storedItems = append(storedItems, *stored)
	}
	if err := s.addMediathekJobStatuses(ctx, storedItems); err != nil {
		http.Error(w, fmt.Sprintf("load Mediathek job statuses: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"items":      storedItems,
		"query_info": response.QueryInfo,
	})
}

const mediathekAPIMaxPageSize = 200

func searchMediathekResults(
	ctx context.Context,
	client *mediathek.Client,
	query mediathek.SearchQuery,
) (*mediathek.SearchResponse, error) {
	if query.Size <= mediathekAPIMaxPageSize {
		return client.Search(ctx, query)
	}

	response := &mediathek.SearchResponse{Results: make([]mediathek.Item, 0, query.Size)}
	offset := query.Offset
	for len(response.Results) < query.Size {
		pageQuery := query
		pageQuery.Offset = offset
		pageQuery.Size = min(mediathekAPIMaxPageSize, query.Size-len(response.Results))
		page, err := client.Search(ctx, pageQuery)
		if err != nil {
			return nil, err
		}
		if len(response.Results) == 0 {
			response.QueryInfo = page.QueryInfo
		}
		if len(page.Results) == 0 {
			break
		}
		response.Results = append(response.Results, page.Results...)
		offset += len(page.Results)
		if page.QueryInfo.TotalResults > 0 && int64(offset) >= page.QueryInfo.TotalResults {
			break
		}
	}
	return response, nil
}

func (s *Server) handleMediathekItems(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	page := 1
	if raw := query.Get("page"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			http.Error(w, "page must be a positive integer", http.StatusBadRequest)
			return
		}
		page = value
	}
	limit := 50
	if raw := query.Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			http.Error(w, "limit must be between 1 and 100", http.StatusBadRequest)
			return
		}
		limit = value
	}
	items, total, err := s.store.ListMediathekItems(
		r.Context(), query.Get("q"), query.Get("content_type"), limit, (page-1)*limit,
	)
	if err != nil {
		if errors.Is(err, store.ErrInvalidContentType) {
			http.Error(w, err.Error(), http.StatusBadRequest)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	filtered := items[:0]
	for i := range items {
		if mediathek.IsAudioDescription(items[i].Title) {
			continue
		}
		if err := s.enrichMediathekItem(r.Context(), &items[i], false); err != nil {
			http.Error(w, fmt.Sprintf("classify stored Mediathek result: %v", err), http.StatusInternalServerError)
			return
		}
		filtered = append(filtered, items[i])
	}
	items = filtered
	if err := s.addMediathekJobStatuses(r.Context(), items); err != nil {
		http.Error(w, fmt.Sprintf("load Mediathek job statuses: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"items": items, "total": total, "page": page, "limit": limit,
		"totalPages": (total + limit - 1) / limit,
	})
}

func (s *Server) enrichMediathekItem(ctx context.Context, item *store.MediathekItemRow, forceSeries bool) error {
	parsed := mediathek.ParseEpisodeTitle(item.Topic, item.Title)
	if item.ContentType == "unknown" && (forceSeries || parsed.Numbered) {
		var season, episode *int
		if parsed.Numbered {
			season = &parsed.SeasonNumber
			episode = &parsed.EpisodeNumber
		}
		if err := s.store.SetMediathekMapping(
			ctx, item.ID, "series_episode", item.Topic, season, episode,
		); err != nil {
			return err
		}
		item.ContentType = "series_episode"
		item.SeriesTitle = item.Topic
		if parsed.Numbered {
			item.SeasonNumber = parsed.SeasonNumber
			item.EpisodeNumber = parsed.EpisodeNumber
		}
	}
	item.EpisodeTitle = parsed.Title
	item.PartNumber = parsed.PartNumber
	return nil
}

func (s *Server) addMediathekJobStatuses(ctx context.Context, items []store.MediathekItemRow) error {
	statuses, err := s.store.JobStatusByMediaSource(ctx, store.SourceMediathek)
	if err != nil {
		return err
	}
	for i := range items {
		kind := "vod"
		if items[i].ContentType == "series_episode" {
			kind = "episode"
		}
		items[i].JobStatus = statuses[store.JobStatusKey(kind, int(items[i].ID))]
	}
	return nil
}

func (s *Server) handleListMediathekSubscriptions(w http.ResponseWriter, r *http.Request) {
	subscriptions, err := s.store.ListMediathekSubscriptions(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("list Mediathek subscriptions: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"subscriptions": subscriptions})
}

func (s *Server) handleCreateMediathekSubscription(w http.ResponseWriter, r *http.Request) {
	if s.mediathek == nil {
		http.Error(w, "MediathekViewWeb integration is disabled", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var filter store.MediathekSubscriptionFilter
	if err := json.NewDecoder(r.Body).Decode(&filter); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	id, err := s.store.CreateMediathekSubscription(r.Context(), filter)
	switch {
	case errors.Is(err, store.ErrMediathekSubscriptionExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, store.ErrInvalidMediathekSubscription):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]int64{"id": id})
	}
}

func (s *Server) handleDeleteMediathekSubscription(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid Mediathek subscription id", http.StatusBadRequest)
		return
	}
	err = s.store.DeleteMediathekSubscription(r.Context(), id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, "Mediathek subscription not found", http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, map[string]string{"status": "deleted"})
	}
}

func (s *Server) handleSyncMediathekSubscriptions(w http.ResponseWriter, r *http.Request) {
	if s.mediathekSync == nil {
		http.Error(w, "Mediathek subscription sync is disabled", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := s.mediathekSync.SyncOnce(ctx); err != nil {
		http.Error(w, fmt.Sprintf("sync Mediathek subscriptions: %v", err), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]string{"status": "synchronized"})
}

func (s *Server) handleClassifyMediathekItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.Error(w, "invalid Mediathek item id", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input struct {
		ContentType   string `json:"content_type"`
		SeriesTitle   string `json:"series_title"`
		SeasonNumber  *int   `json:"season_number"`
		EpisodeNumber *int   `json:"episode_number"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	err = s.store.SetMediathekMapping(
		r.Context(), id, input.ContentType, input.SeriesTitle, input.SeasonNumber, input.EpisodeNumber,
	)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, "Mediathek item not found", http.StatusNotFound)
	case errors.Is(err, store.ErrInvalidContentType), errors.Is(err, store.ErrInvalidMediathekMapping):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		writeJSON(w, map[string]string{"content_type": input.ContentType})
	}
}

func (s *Server) handleQueueMediathekItem(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.ID < 1 {
		http.Error(w, "invalid Mediathek item id", http.StatusBadRequest)
		return
	}
	item, err := s.store.GetMediathekItem(r.Context(), input.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if item == nil {
		http.Error(w, "Mediathek item not found", http.StatusNotFound)
		return
	}
	if mediathek.IsAudioDescription(item.Title) {
		http.Error(w, "Audiodeskription-Titel werden nicht zur Warteschlange hinzugefügt", http.StatusConflict)
		return
	}
	var destPath string
	switch item.ContentType {
	case "movie":
		if s.enqueueCfg.MoviesDir == "" || plex.Sanitize(item.Title) == "" {
			http.Error(w, "valid movie metadata and movie library path are required", http.StatusConflict)
			return
		}
		destPath = plex.MoviePath(s.enqueueCfg.MoviesDir, item.Title, 0)
	case "series_episode":
		if s.enqueueCfg.SeriesDir == "" || plex.Sanitize(item.SeriesTitle) == "" {
			http.Error(w, "series title and series library path are required", http.StatusConflict)
			return
		}
		parsed := mediathek.ParseEpisodeTitle(item.Topic, item.Title)
		if parsed.Numbered {
			destPath = plex.EpisodePartPath(
				s.enqueueCfg.SeriesDir, item.SeriesTitle,
				parsed.SeasonNumber, parsed.EpisodeNumber, parsed.PartNumber,
			)
		} else if item.EpisodeNumber > 0 {
			destPath = plex.EpisodePartPath(
				s.enqueueCfg.SeriesDir, item.SeriesTitle,
				item.SeasonNumber, item.EpisodeNumber, parsed.PartNumber,
			)
		} else {
			destPath, err = plex.MediathekUnnumberedEpisodePath(
				s.enqueueCfg.SeriesDir, item.SeriesTitle, parsed.Title, item.Timestamp,
			)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
	case "unknown":
		http.Error(w, "content type must be classified before queueing", http.StatusConflict)
		return
	default:
		http.Error(w, "unsupported Mediathek content type", http.StatusConflict)
		return
	}
	kind := "vod"
	if item.ContentType == "series_episode" {
		kind = "episode"
	}
	statuses, err := s.store.JobStatusByMediaSource(r.Context(), store.SourceMediathek)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	destinationExists, err := mediathekDestinationExists(destPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if statuses[store.JobStatusKey(kind, int(item.ID))] == "completed" || destinationExists {
		jobID, err := s.store.RequestMediathekRedownload(r.Context(), item.ID, destPath)
		if err != nil {
			if errors.Is(err, store.ErrAlreadyQueued) {
				http.Error(w, "Mediathek item is already queued", http.StatusConflict)
			} else {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		writeJSON(w, map[string]any{
			"job_id": jobID, "dest_path": destPath, "status": "pending",
			"phase":   "awaiting_confirmation",
			"message": "Vorhandene Datei erkannt; Überschreiben muss in der Warteschlange bestätigt werden.",
		})
		return
	}
	jobID, err := s.store.EnqueueMediathekItem(r.Context(), item.ID, destPath)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrAlreadyQueued):
			http.Error(w, "Mediathek item is already queued", http.StatusConflict)
		case errors.Is(err, sql.ErrNoRows):
			http.Error(w, "Mediathek item not found", http.StatusNotFound)
		case errors.Is(err, store.ErrInvalidContentType), errors.Is(err, store.ErrInvalidMediathekMapping):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, map[string]any{"job_id": jobID, "dest_path": destPath, "status": "pending"})
}

func (s *Server) handleCategories(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	kind := strings.ToLower(r.URL.Query().Get("type"))
	if kind != "vod" && kind != "series" {
		http.Error(w, "type must be vod or series", http.StatusBadRequest)
		return
	}

	hideAdult := r.URL.Query().Get("nsfw") != "0"
	categories, err := s.store.ListCategoriesFiltered(ctx, kind, hideAdult)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, categories)
}

func (s *Server) handleCatalog(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	query := r.URL.Query()

	kind := strings.ToLower(query.Get("type"))
	if kind != "vod" && kind != "series" {
		http.Error(w, "type must be vod or series", http.StatusBadRequest)
		return
	}

	categoryID, err := strconv.Atoi(query.Get("category_id"))
	if err != nil && query.Get("category_id") != "" {
		http.Error(w, "invalid category_id", http.StatusBadRequest)
		return
	}

	page, _ := strconv.Atoi(query.Get("page"))
	if page < 1 {
		page = 1
	}

	limit, _ := strconv.Atoi(query.Get("limit"))
	if limit < 1 || limit > 100 {
		limit = 50
	}

	offset := (page - 1) * limit
	search := strings.TrimSpace(query.Get("q"))
	hideAdult := query.Get("nsfw") != "0"
	sort := strings.TrimSpace(query.Get("sort"))

	var items any
	var total int

	switch kind {
	case "vod":
		result, count, err := s.store.ListVODPageSorted(
			ctx, categoryID, search, limit, offset, hideAdult, sort,
		)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		items = result
		total = count

	case "series":
		result, count, err := s.store.ListSeriesPageSorted(
			ctx, categoryID, search, limit, offset, hideAdult, sort,
		)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		items = result
		total = count
	}

	writeJSON(w, map[string]any{
		"type":       kind,
		"items":      items,
		"total":      total,
		"page":       page,
		"limit":      limit,
		"totalPages": (total + limit - 1) / limit,
	})
}

func (s *Server) handleMovie(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.Error(w, "invalid movie id", http.StatusBadRequest)
		return
	}

	movie, err := s.store.GetVOD(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if movie == nil {
		http.Error(w, "movie not found", http.StatusNotFound)
		return
	}

	writeJSON(w, map[string]any{
		"movie": movie,
	})
}

func (s *Server) handleMovieCover(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.Error(w, "invalid movie id", http.StatusBadRequest)
		return
	}
	movie, err := s.store.GetVOD(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if movie == nil || strings.TrimSpace(movie.StreamIcon) == "" {
		http.Error(w, "cover not available", http.StatusNotFound)
		return
	}

	coverURL, err := url.Parse(strings.TrimSpace(movie.StreamIcon))
	if err != nil || (coverURL.Scheme != "http" && coverURL.Scheme != "https") || coverURL.Host == "" {
		http.Error(w, "invalid cover URL", http.StatusBadGateway)
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, coverURL.String(), nil)
	if err != nil {
		http.Error(w, "invalid cover URL", http.StatusBadGateway)
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		http.Error(w, "cover could not be loaded", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		http.Error(w, "cover upstream returned an error", http.StatusBadGateway)
		return
	}

	contentType := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(contentType), "image/") {
		http.Error(w, "cover response is not an image", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 20<<20))
}

func (s *Server) handleQueueMovie(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// Request-Body begrenzen.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var request struct {
		ID int `json:"id"`
	}

	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}

	if request.ID <= 0 {
		http.Error(w, "invalid movie id", http.StatusBadRequest)
		return
	}

	// Film aus dem lokalen Katalog laden.
	movie, err := s.store.GetVOD(ctx, request.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if movie == nil {
		http.Error(w, "movie not found", http.StatusNotFound)
		return
	}

	// Bestehende Kataloglogik für Zielpfad und Warteschlange verwenden.
	err = catalog.EnqueueVOD(ctx, s.store, s.enqueueCfg, *movie)
	if err != nil {
		if errors.Is(err, store.ErrAlreadyQueued) {
			w.WriteHeader(http.StatusConflict)
			writeJSON(w, map[string]any{
				"status":  "already_queued",
				"message": "Dieser Film befindet sich bereits in der Warteschlange.",
			})
			return
		}

		log.Printf("queue movie %d failed: %v", request.ID, err)
		http.Error(w, "movie could not be queued", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{
		"status":  "queued",
		"message": "Film wurde zur Warteschlange hinzugefügt.",
	})
}

// handleMovieQueueStatus returns the current queue status of a movie.
func (s *Server) handleMovieQueueStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.Error(w, "invalid movie id", http.StatusBadRequest)
		return
	}

	statuses, err := s.store.JobStatusBySource(ctx)
	if err != nil {
		log.Printf("get movie queue status %d failed: %v", id, err)
		http.Error(w, "queue status could not be loaded", http.StatusInternalServerError)
		return
	}
	status := statuses[store.JobStatusKey("vod", id)]

	writeJSON(w, map[string]any{
		"queued":     status == "pending" || status == "active",
		"status":     status,
		"downloaded": status == "completed",
	})
}

// handleRemoveMovieFromQueue cancels a pending or active movie download.
func (s *Server) handleRemoveMovieFromQueue(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.Error(w, "invalid movie id", http.StatusBadRequest)
		return
	}

	status, err := s.store.RemoveQueuedJobBySource(ctx, "vod", id)
	if err != nil {
		log.Printf("remove movie %d from queue failed: %v", id, err)
		http.Error(w, "movie could not be removed from queue", http.StatusInternalServerError)
		return
	}

	if status == "" {
		writeJSON(w, map[string]any{
			"status":  "not_queued",
			"queued":  false,
			"message": "Dieser Film befindet sich nicht mehr in der Warteschlange.",
		})
		return
	}

	message := "Film wurde aus der Warteschlange entfernt."
	if status == "active" {
		message = "Der Abbruch des laufenden Downloads wurde angefordert."
	}

	writeJSON(w, map[string]any{
		"status":  "cancelled",
		"queued":  false,
		"message": message,
	})
}

func (s *Server) handleEpisodeQueueStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.Error(w, "invalid episode id", http.StatusBadRequest)
		return
	}

	statuses, err := s.store.JobStatusBySource(ctx)
	if err != nil {
		log.Printf("get episode queue status %d failed: %v", id, err)
		http.Error(w, "queue status could not be loaded", http.StatusInternalServerError)
		return
	}
	status := statuses[store.JobStatusKey("episode", id)]
	writeJSON(w, map[string]any{
		"queued":     status == "pending" || status == "active",
		"status":     status,
		"downloaded": status == "completed",
	})
}

func (s *Server) handleQueueEpisode(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var request struct {
		SeriesID  int `json:"series_id"`
		EpisodeID int `json:"episode_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if request.SeriesID <= 0 || request.EpisodeID <= 0 {
		http.Error(w, "invalid series or episode id", http.StatusBadRequest)
		return
	}

	show, err := s.store.GetSeries(ctx, request.SeriesID)
	if err != nil || show == nil {
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		} else {
			http.Error(w, "series not found", http.StatusNotFound)
		}
		return
	}

	episode, err := s.store.GetEpisode(ctx, request.EpisodeID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if episode == nil || episode.SeriesID != request.SeriesID {
		http.Error(w, "episode not found", http.StatusNotFound)
		return
	}
	err = catalog.EnqueueEpisode(ctx, s.store, s.enqueueCfg, *show, *episode)
	if err != nil {
		if errors.Is(err, store.ErrAlreadyQueued) {
			w.WriteHeader(http.StatusConflict)
			writeJSON(w, map[string]any{"status": "already_queued", "queued": true})
			return
		}
		http.Error(w, "episode could not be queued", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{"status": "queued", "queued": true})
}

func (s *Server) handleRemoveEpisodeFromQueue(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.Error(w, "invalid episode id", http.StatusBadRequest)
		return
	}
	status, err := s.store.RemoveQueuedJobBySource(ctx, "episode", id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "cancelled", "queued": false, "previous_status": status})
}

func (s *Server) handleSeasonQueueStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	seriesID, err := strconv.Atoi(r.URL.Query().Get("series_id"))
	season, err2 := strconv.Atoi(r.URL.Query().Get("season"))
	if err != nil || err2 != nil || seriesID <= 0 || season < 0 {
		http.Error(w, "invalid series or season", http.StatusBadRequest)
		return
	}
	episodes, err := s.store.ListEpisodes(ctx, seriesID, season)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	statuses, err := s.store.JobStatusBySource(ctx)
	if err != nil {
		log.Printf("get season queue status %d/%d failed: %v", seriesID, season, err)
		http.Error(w, "queue status could not be loaded", http.StatusInternalServerError)
		return
	}
	queued := 0
	downloaded := 0
	for _, episode := range episodes {
		status := statuses[store.JobStatusKey("episode", episode.EpisodeID)]
		if status == "pending" || status == "active" {
			queued++
		}
		if status == "completed" {
			downloaded++
		}
	}
	writeJSON(w, map[string]any{
		"queued":        queued > 0,
		"queued_count":  queued,
		"episode_count": len(episodes),
		"downloaded":    len(episodes) > 0 && downloaded == len(episodes),
	})
}

func (s *Server) handleQueueSeason(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var request struct {
		SeriesID int `json:"series_id"`
		Season   int `json:"season"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if request.SeriesID <= 0 || request.Season < 0 {
		http.Error(w, "invalid series or season", http.StatusBadRequest)
		return
	}
	show, err := s.store.GetSeries(ctx, request.SeriesID)
	if err != nil || show == nil {
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		} else {
			http.Error(w, "series not found", http.StatusNotFound)
		}
		return
	}
	count, err := catalog.EnqueueSeason(ctx, s.store, s.enqueueCfg, *show, request.Season)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{"status": "queued", "queued": true, "queued_count": count})
}

func (s *Server) handleRemoveSeasonFromQueue(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	seriesID, err := strconv.Atoi(r.URL.Query().Get("series_id"))
	season, err2 := strconv.Atoi(r.URL.Query().Get("season"))
	if err != nil || err2 != nil || seriesID <= 0 || season < 0 {
		http.Error(w, "invalid series or season", http.StatusBadRequest)
		return
	}
	cancelled, err := s.store.RemoveQueuedEpisodeJobsForSeason(ctx, seriesID, season)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "cancelled", "queued": false, "cancelled_count": cancelled})
}

func (s *Server) handleSeriesQueueStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	seriesID, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || seriesID <= 0 {
		http.Error(w, "invalid series id", http.StatusBadRequest)
		return
	}

	seasons, err := s.store.ListSeasons(ctx, seriesID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	statuses, err := s.store.JobStatusBySource(ctx)
	if err != nil {
		log.Printf("get series queue status %d failed: %v", seriesID, err)
		http.Error(w, "queue status could not be loaded", http.StatusInternalServerError)
		return
	}
	queuedCount := 0
	episodeCount := 0
	for _, season := range seasons {
		seasonEpisodes, err := s.store.ListEpisodes(ctx, seriesID, season.SeasonNumber)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		episodeCount += len(seasonEpisodes)
		for _, episode := range seasonEpisodes {
			status := statuses[store.JobStatusKey("episode", episode.EpisodeID)]
			if status == "pending" || status == "active" {
				queuedCount++
			}
		}
	}
	writeJSON(w, map[string]any{
		"queued":        queuedCount > 0,
		"queued_count":  queuedCount,
		"episode_count": episodeCount,
	})
}

func (s *Server) handleQueueSeries(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var request struct {
		SeriesID int `json:"series_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if request.SeriesID <= 0 {
		http.Error(w, "invalid series id", http.StatusBadRequest)
		return
	}

	show, err := s.store.GetSeries(ctx, request.SeriesID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if show == nil {
		http.Error(w, "series not found", http.StatusNotFound)
		return
	}

	count, err := catalog.EnqueueSeries(ctx, s.store, s.xtream, s.enqueueCfg, *show)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{
		"status":       "queued",
		"queued":       true,
		"queued_count": count,
	})
}

func (s *Server) handleRemoveSeriesFromQueue(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	seriesID, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || seriesID <= 0 {
		http.Error(w, "invalid series id", http.StatusBadRequest)
		return
	}
	cancelled, err := s.store.RemoveQueuedEpisodeJobsForSeries(ctx, seriesID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"status":          "cancelled",
		"queued":          false,
		"cancelled_count": cancelled,
	})
}

func (s *Server) handleSeries(w http.ResponseWriter, r *http.Request) {
	// Der erste Abruf kann eine externe API-Anfrage auslösen.
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.Error(w, "invalid series id", http.StatusBadRequest)
		return
	}

	series, err := s.store.GetSeries(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if series == nil {
		http.Error(w, "series not found", http.StatusNotFound)
		return
	}

	fetched, err := s.store.SeriesDetailsFetched(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Noch nicht geladen: Details beim Xtream-Anbieter abrufen.
	if !fetched {
		if s.xtream == nil {
			http.Error(w, "Xtream client not configured", http.StatusInternalServerError)
			return
		}

		info, err := s.xtream.GetSeriesInfo(ctx, id)
		if err != nil {
			log.Printf("get_series_info for series %d failed: %v", id, err)
			http.Error(w, "series details could not be fetched", http.StatusBadGateway)
			return
		}

		seasons := make([]store.SeasonRow, 0, len(info.Seasons))

		for _, season := range info.Seasons {
			seasons = append(seasons, store.SeasonRow{
				SeriesID:     id,
				SeasonNumber: season.SeasonNumber,
				Name:         season.Name,
				Overview:     season.Overview,
				CoverURL:     season.Cover,
			})
		}

		episodes := make([]store.EpisodeRow, 0)

		for seasonKey, seasonEpisodes := range info.Episodes {
			seasonNumber, err := strconv.Atoi(seasonKey)
			if err != nil {
				http.Error(w, "invalid season number in provider response", http.StatusBadGateway)
				return
			}

			for _, episode := range seasonEpisodes {
				episodeID, err := strconv.Atoi(episode.ID)
				if err != nil || episodeID <= 0 {
					http.Error(w, "invalid episode id in provider response", http.StatusBadGateway)
					return
				}

				episodes = append(episodes, store.EpisodeRow{
					EpisodeID:    episodeID,
					SeriesID:     id,
					SeasonNumber: seasonNumber,
					EpisodeNum:   episode.EpisodeNum,
					Title:        episode.Title,
					Plot:         episode.Info.Plot,
					ContainerExt: episode.ContainerExtension,
					DurationSecs: parseDurationSeconds(episode.Info.Duration),
				})
			}
		}

		// Erst Daten speichern, dann den Abruf als erfolgreich markieren.
		if err := s.store.ReplaceSeasonsAndEpisodes(ctx, id, seasons, episodes); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		if err := s.store.MarkSeriesDetailsFetched(ctx, id); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		log.Printf(
			"series details cached: %s (ID %d, %d seasons, %d episodes)",
			series.Name, id, len(seasons), len(episodes),
		)
	}

	// Ab hier kommen die Daten aus SQLite.
	seasons, err := s.store.ListSeasons(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, map[string]any{
		"series":  series,
		"seasons": seasons,
	})
}

// parseDurationSeconds converts provider durations such as "2700",
// "00:45:00" or "01:30:15" into seconds.
func parseDurationSeconds(value string) int {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}

	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return seconds
	}

	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0
	}

	values := make([]int, len(parts))
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return 0
		}
		values[i] = n
	}

	if len(values) == 2 {
		return values[0]*60 + values[1]
	}

	return values[0]*3600 + values[1]*60 + values[2]
}

func (s *Server) handleEpisodes(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	query := r.URL.Query()

	seriesID, err := strconv.Atoi(query.Get("series_id"))
	if err != nil || seriesID <= 0 {
		http.Error(w, "invalid series_id", http.StatusBadRequest)
		return
	}

	season, err := strconv.Atoi(query.Get("season"))
	if err != nil || season < 0 {
		http.Error(w, "invalid season", http.StatusBadRequest)
		return
	}

	episodes, err := s.store.ListEpisodes(ctx, seriesID, season)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, map[string]any{
		"episodes": episodes,
	})
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	statuses := make([]string, 0)
	if value := strings.TrimSpace(r.URL.Query().Get("status")); value != "" {
		for _, status := range strings.Split(value, ",") {
			status = strings.TrimSpace(status)
			switch status {
			case "pending", "active", "completed", "failed", "cancelled":
				statuses = append(statuses, status)
			default:
				http.Error(w, "invalid job status", http.StatusBadRequest)
				return
			}
		}
	}

	jobs, err := s.store.ListJobs(ctx, statuses...)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	completedMediathekJobs, err := s.store.CompletedJobKeysBySource(ctx, store.SourceMediathek)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	items := make([]map[string]any, 0, len(jobs))
	for _, job := range jobs {
		name := strings.TrimSuffix(filepath.Base(job.DestPath), filepath.Ext(job.DestPath))
		if name == "" || name == "." {
			name = fmt.Sprintf("%s #%d", job.Kind, job.SourceID)
		}
		item := map[string]any{
			"id":                job.ID,
			"source":            job.Source,
			"kind":              job.Kind,
			"source_id":         job.SourceID,
			"content_type":      job.ContentType,
			"name":              name,
			"status":            job.Status,
			"dest_path":         job.DestPath,
			"progress_bytes":    job.ProgressBytes,
			"total_bytes":       job.TotalBytes,
			"attempts":          job.Attempts,
			"last_error":        job.LastError,
			"created_at":        job.CreatedAt,
			"started_at":        job.StartedAt,
			"completed_at":      job.CompletedAt,
			"queue_position":    job.QueuePosition,
			"phase":             job.Phase,
			"phase_started_at":  job.PhaseStartedAt,
			"overwrite_allowed": job.OverwriteAllowed,
			"series_id":         job.SeriesID,
			"season":            job.SeasonNumber,
			"episode_number":    job.EpisodeNumber,
		}
		if job.Source == store.SourceMediathek {
			item["has_completed_download"] = completedMediathekJobs[store.JobStatusKey(job.Kind, job.SourceID)]
			mediathekItem, err := s.store.GetMediathekItem(ctx, int64(job.SourceID))
			if err != nil {
				http.Error(w, fmt.Sprintf("load Mediathek queue item: %v", err), http.StatusInternalServerError)
				return
			}
			if mediathekItem != nil {
				item["channel"] = mediathekItem.Channel
				if job.Kind == "episode" {
					item["series_id"] = "mediathek:" + mediathekItem.SeriesTitle
					item["series_name"] = mediathekItem.SeriesTitle
					item["season"] = mediathekItem.SeasonNumber
					item["episode_number"] = mediathekItem.EpisodeNumber
					item["episode_title"] = mediathekItem.Title
				}
			}
		}
		if job.Kind == "episode" {
			if job.Source == store.SourceIPTV && job.SeriesID != 0 {
				item["series_id"] = job.SeriesID
				item["season"] = job.SeasonNumber
				item["episode_number"] = job.EpisodeNumber
			}
			if job.Source == store.SourceIPTV {
				episode, err := s.store.GetEpisode(ctx, job.SourceID)
				if err == nil && episode != nil {
					item["series_id"] = episode.SeriesID
					item["season"] = episode.SeasonNumber
					item["episode_number"] = episode.EpisodeNum
					item["episode_title"] = episode.Title
					if show, err := s.store.GetSeries(ctx, episode.SeriesID); err == nil && show != nil {
						item["series_name"] = show.Name
					}
				}
			}
		}
		items = append(items, item)
	}

	writeJSON(w, map[string]any{"jobs": items})
}

func (s *Server) handleReorderQueue(w http.ResponseWriter, r *http.Request) {
	var request struct {
		JobIDs []int64 `json:"job_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if len(request.JobIDs) == 0 {
		http.Error(w, "job_ids is required", http.StatusBadRequest)
		return
	}
	if err := s.store.ReorderPendingJobs(r.Context(), request.JobIDs); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "reordered", "count": len(request.JobIDs)})
}

func jobIDFromRequest(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid job id")
	}
	return id, nil
}

func (s *Server) handleRetryJob(w http.ResponseWriter, r *http.Request) {
	id, err := jobIDFromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	status, err := s.store.GetJobStatus(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if status == "" {
		http.Error(w, "job not found", http.StatusNotFound)
		return
	}
	if status != "failed" && status != "cancelled" {
		http.Error(w, "only failed or cancelled jobs can be retried", http.StatusConflict)
		return
	}
	if err := s.store.RetryJob(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "pending", "message": "Auftrag wurde erneut eingereiht."})
}

func (s *Server) handleRequestMediathekJobRedownload(w http.ResponseWriter, r *http.Request) {
	id, err := jobIDFromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.RequestMediathekJobRedownload(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrJobNotRedownloadable) || errors.Is(err, store.ErrAlreadyQueued) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"status":  "pending",
		"message": "Erneuter Download angefordert. Überschreiben muss noch bestätigt werden.",
	})
}

func (s *Server) handleConfirmMediathekRedownload(w http.ResponseWriter, r *http.Request) {
	id, err := jobIDFromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.ConfirmMediathekRedownload(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrJobNotAwaitingConfirmation) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"status":  "pending",
		"message": "Erneuter Download freigegeben; die vorhandene Datei darf überschrieben werden.",
	})
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	id, err := jobIDFromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	status, err := s.store.GetJobStatus(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if status == "" {
		http.Error(w, "job not found", http.StatusNotFound)
		return
	}
	if status != "pending" && status != "active" {
		http.Error(w, "only pending or active jobs can be cancelled", http.StatusConflict)
		return
	}
	if err := s.store.CancelJob(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "cancelled", "message": "Auftrag wurde abgebrochen."})
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	id, err := jobIDFromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	status, err := s.store.GetJobStatus(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if status == "" {
		http.Error(w, "job not found", http.StatusNotFound)
		return
	}
	if status == "pending" || status == "active" {
		if err := s.store.CancelJob(r.Context(), id); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if err := s.store.DeleteJob(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"status": "deleted", "message": "Auftrag wurde entfernt."})
}

func (s *Server) handleDeleteCompletedJobs(w http.ResponseWriter, r *http.Request) {
	removed, err := s.store.DeleteCompletedJobs(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("remove completed jobs: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"status":        "deleted",
		"deleted_count": removed,
		"message":       fmt.Sprintf("%d abgeschlossene Warteschlangeneinträge entfernt; Mediendateien wurden nicht gelöscht.", removed),
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	if err := s.store.DB().PingContext(ctx); err != nil {
		http.Error(w, "Datenbank nicht erreichbar", http.StatusServiceUnavailable)
		return
	}

	writeJSON(w, map[string]any{
		"status":   "ok",
		"database": "connected",
	})
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	db := s.store.DB()

	var vodCount, seriesCount, categoryCount int64

	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM vods").Scan(&vodCount); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM series").Scan(&seriesCount); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if err := db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM categories").Scan(&categoryCount); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	rows, err := db.QueryContext(ctx, `
		SELECT status, COUNT(*)
		FROM jobs
		GROUP BY status
	`)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	jobCounts := map[string]int64{
		"pending":   0,
		"active":    0,
		"completed": 0,
		"failed":    0,
		"cancelled": 0,
	}

	for rows.Next() {
		var status string
		var count int64

		if err := rows.Scan(&status, &count); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		jobCounts[status] = count
	}

	if err := rows.Err(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, map[string]any{
		"catalog": map[string]int64{
			"movies":     vodCount,
			"series":     seriesCount,
			"categories": categoryCount,
		},
		"jobs": jobCounts,
	})
}

func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("JSON response error: %v", err)
	}
}
