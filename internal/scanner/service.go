package scanner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"anime-indexer/internal/config"
	"anime-indexer/internal/model"
	"anime-indexer/internal/provider"
	"anime-indexer/internal/thumbgen"
)

const (
	defaultRequestDelay = 800 * time.Millisecond
	maxLogEntries       = 120
)

// MediaStore defines the database operations required for media items, meta items, and files.
type MediaStore interface {
	ListByLibrary(ctx context.Context, libraryID int64) ([]model.MediaItem, error)
	GetByID(ctx context.Context, id int64) (*model.MediaItem, error)
	GetByFolderName(ctx context.Context, libraryID int64, folderName string) (*model.MediaItem, error)
	Upsert(ctx context.Context, item *model.MediaItem, coverBlob []byte) error
	UpdateFolderPath(ctx context.Context, libraryID int64, folderName, newPath string) error
	UpdateCoverBlob(ctx context.Context, id int64, coverBlob []byte) error
	ReplaceMetaItems(ctx context.Context, mediaItemID int64, items []model.MetaItem) error
	ListFilesByMediaID(ctx context.Context, mediaItemID int64) ([]model.MediaFile, error)
	ReplaceFiles(ctx context.Context, mediaItemID int64, files []model.MediaFile) error
	DeleteByID(ctx context.Context, id int64) error
	DeleteByFolderNames(ctx context.Context, libraryID int64, folderNames []string) (int64, error)
}

// LibraryStore defines the database operations required to look up configured libraries.
type LibraryStore interface {
	GetByID(ctx context.Context, id int64) (*model.Library, error)
}

// Service coordinates multi-library directory comparison, repeatable scans, ambiguity resolution,
// batch manual post-processing, meta backfill, file scanning, and direct item management.
type Service struct {
	mu           sync.Mutex
	registry     *provider.Registry
	mediaStore   MediaStore
	libStore     LibraryStore
	getConfig    func() config.Config
	thumbGen     *thumbgen.Generator
	requestDelay time.Duration

	libraryID        int64
	libraryName      string
	phase            model.ScanPhase
	currentItem      string
	processed        int
	total            int
	addedCount       int
	updatedCount     int
	skippedCount     int
	selectFolder     string
	selectSearchTerm string
	candidates       []model.MetadataCandidate
	unmatched        []model.UnmatchedEntry
	logs             []string
	lastError        string

	selectChan chan string
	scanCancel context.CancelFunc
}

// NewService constructs a repeatable multi-library scan service in PhaseIdle.
func NewService(registry *provider.Registry, mediaStore MediaStore, libStore LibraryStore, getConfig func() config.Config) *Service {
	if getConfig == nil {
		getConfig = func() config.Config { return config.Config{} }
	}
	return &Service{
		registry:     registry,
		mediaStore:   mediaStore,
		libStore:     libStore,
		getConfig:    getConfig,
		thumbGen:     thumbgen.NewGenerator(),
		requestDelay: defaultRequestDelay,
		phase:        model.PhaseIdle,
		selectChan:   make(chan string, 1),
	}
}

// SetThumbGenerator overrides the thumbnail/cover generator (primarily for tests or shared server instances).
func (s *Service) SetThumbGenerator(g *thumbgen.Generator) {
	if g == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.thumbGen = g
}

// ThumbGenerator returns the active thumbnail/cover generator.
func (s *Service) ThumbGenerator() *thumbgen.Generator {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.thumbGen == nil {
		s.thumbGen = thumbgen.NewGenerator()
	}
	return s.thumbGen
}

func (s *Service) currentFFmpegAndCache() (string, string) {
	var cfg config.Config
	if s.getConfig != nil {
		cfg = s.getConfig()
	}
	return thumbgen.ResolveFFmpegPath(cfg.FFmpegPath), cfg.ThumbCacheDir()
}

// SetRequestDelay overrides the pause between consecutive remote API calls (primarily for tests).
func (s *Service) SetRequestDelay(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requestDelay = d
}

// Configure updates database repositories when no scan or batch operation is active.
func (s *Service) Configure(mediaStore MediaStore, libStore LibraryStore) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.phase == model.PhaseScanning || s.phase == model.PhaseSelecting || s.phase == model.PhaseProcessing {
		return errors.New("Konfiguration kann nicht während eines laufenden Scans geändert werden")
	}

	s.mediaStore = mediaStore
	s.libStore = libStore
	s.libraryID = 0
	s.libraryName = ""
	s.phase = model.PhaseIdle
	s.currentItem = ""
	s.processed = 0
	s.total = 0
	s.addedCount = 0
	s.updatedCount = 0
	s.skippedCount = 0
	s.selectFolder = ""
	s.selectSearchTerm = ""
	s.candidates = nil
	s.unmatched = nil
	s.lastError = ""
	return nil
}

// Snapshot returns a thread-safe copy of the current scan state.
func (s *Service) Snapshot() model.ScanSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	candidatesCopy := make([]model.MetadataCandidate, len(s.candidates))
	copy(candidatesCopy, s.candidates)

	unmatchedCopy := make([]model.UnmatchedEntry, len(s.unmatched))
	copy(unmatchedCopy, s.unmatched)

	logsCopy := make([]string, len(s.logs))
	copy(logsCopy, s.logs)

	return model.ScanSnapshot{
		LibraryID:        s.libraryID,
		LibraryName:      s.libraryName,
		Phase:            s.phase,
		CurrentItem:      s.currentItem,
		Processed:        s.processed,
		Total:            s.total,
		AddedCount:       s.addedCount,
		UpdatedCount:     s.updatedCount,
		SkippedCount:     s.skippedCount,
		SelectFolder:     s.selectFolder,
		SelectSearchTerm: s.selectSearchTerm,
		Candidates:       candidatesCopy,
		Unmatched:        unmatchedCopy,
		UnmatchedCount:   len(unmatchedCopy),
		Logs:             logsCopy,
		LastError:        s.lastError,
	}
}

func (s *Service) addLog(format string, args ...any) {
	msg := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, msg)
	if len(s.logs) > maxLogEntries {
		s.logs = s.logs[len(s.logs)-maxLogEntries:]
	}
}

func (s *Service) resolveLibraryAndProvider(ctx context.Context, libraryID int64) (*model.Library, provider.MetadataProvider, string, MediaStore, error) {
	s.mu.Lock()
	mediaStore := s.mediaStore
	libStore := s.libStore
	reg := s.registry
	cfg := s.getConfig()
	s.mu.Unlock()

	if mediaStore == nil || libStore == nil {
		return nil, nil, "", nil, errors.New("Datenbank ist nicht geöffnet")
	}
	lib, err := libStore.GetByID(ctx, libraryID)
	if err != nil {
		return nil, nil, "", nil, fmt.Errorf("Bibliothek nicht gefunden: %w", err)
	}
	prov, ok := reg.Get(lib.Provider)
	if !ok {
		return nil, nil, "", nil, fmt.Errorf("Provider '%s' ist nicht registriert", lib.Provider)
	}
	effLib, apiKey := cfg.ApplyLibraryOverrides(*lib)
	return &effLib, prov, apiKey, mediaStore, nil
}

// Compare loads all DB items for libraryID and compares them against the library's RootPath.
func (s *Service) Compare(ctx context.Context, libraryID int64) (model.ComparisonReport, error) {
	lib, prov, _, mediaStore, err := s.resolveLibraryAndProvider(ctx, libraryID)
	if err != nil {
		return model.ComparisonReport{}, err
	}

	dbItems, err := mediaStore.ListByLibrary(ctx, lib.ID)
	if err != nil {
		return model.ComparisonReport{}, err
	}
	return Compare(*lib, dbItems, prov.CleanSearchTerm, prov.SearchWebURL), nil
}

// StartScan starts a new incremental scan for changed paths and new local folders in libraryID.
func (s *Service) StartScan(libraryID int64) error {
	lib, prov, apiKey, mediaStore, err := s.resolveLibraryAndProvider(context.Background(), libraryID)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.phase == model.PhaseScanning || s.phase == model.PhaseSelecting || s.phase == model.PhaseProcessing {
		s.mu.Unlock()
		return errors.New("Es läuft bereits ein Scan")
	}

	select {
	case <-s.selectChan:
	default:
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.scanCancel = cancel
	s.libraryID = lib.ID
	s.libraryName = lib.Name
	s.phase = model.PhaseScanning
	s.currentItem = "Initialisiere Vergleich..."
	s.processed = 0
	s.total = 0
	s.addedCount = 0
	s.updatedCount = 0
	s.skippedCount = 0
	s.selectFolder = ""
	s.selectSearchTerm = ""
	s.candidates = nil
	s.unmatched = nil
	s.lastError = ""
	delay := s.requestDelay
	s.mu.Unlock()

	s.addLog("=== Scan gestartet für Bibliothek '%s' (%s) ===", lib.Name, lib.RootPath)
	go s.runScan(ctx, *lib, prov, apiKey, mediaStore, delay)
	return nil
}

func (s *Service) runScan(ctx context.Context, lib model.Library, prov provider.MetadataProvider, apiKey string, mediaStore MediaStore, delay time.Duration) {
	defer func() {
		s.mu.Lock()
		if s.scanCancel != nil {
			s.scanCancel()
			s.scanCancel = nil
		}
		s.mu.Unlock()
	}()

	dbItems, err := mediaStore.ListByLibrary(ctx, lib.ID)
	if err != nil {
		s.addLog("Datenbankfehler: %v", err)
		s.mu.Lock()
		s.lastError = fmt.Sprintf("Datenbankfehler: %v", err)
		s.phase = model.PhaseIdle
		s.currentItem = ""
		s.mu.Unlock()
		return
	}

	report := Compare(lib, dbItems, prov.CleanSearchTerm, prov.SearchWebURL)
	if report.RootDirError != "" {
		s.addLog("Verzeichnisfehler: %s", report.RootDirError)
		s.mu.Lock()
		s.lastError = fmt.Sprintf("Verzeichnis '%s' nicht lesbar: %s", lib.RootPath, report.RootDirError)
		s.phase = model.PhaseIdle
		s.currentItem = ""
		s.mu.Unlock()
		return
	}

	var pathChangedItems []model.ComparisonItem
	var newLocalItems []model.ComparisonItem
	for _, item := range report.Items {
		switch item.Status {
		case model.StatusPathChanged:
			pathChangedItems = append(pathChangedItems, item)
		case model.StatusNewLocal:
			newLocalItems = append(newLocalItems, item)
		}
	}

	totalWork := len(pathChangedItems) + len(newLocalItems)
	s.mu.Lock()
	s.total = totalWork
	s.skippedCount = report.SyncedCount
	s.mu.Unlock()

	s.addLog("Vergleich (%s): %d synchron, %d Pfad geändert, %d neu lokal, %d lokal fehlend.",
		lib.Name, report.SyncedCount, len(pathChangedItems), len(newLocalItems), report.MissingLocalCount)

	if totalWork == 0 {
		s.mu.Lock()
		s.phase = model.PhaseIdle
		s.currentItem = ""
		s.mu.Unlock()
		s.addLog("=== Keine neuen oder geänderten Einträge gefunden. ===")
		return
	}

	for _, item := range pathChangedItems {
		if ctx.Err() != nil {
			s.finishCancelled()
			return
		}
		s.mu.Lock()
		s.currentItem = item.FolderName
		s.mu.Unlock()

		if err := mediaStore.UpdateFolderPath(ctx, lib.ID, item.FolderName, item.LocalPath); err != nil {
			s.addLog("[FEHLER] Pfad-Update für '%s': %v", item.FolderName, err)
		} else {
			s.addLog("[PFAD AKTUALISIERT] '%s' -> %s", item.FolderName, item.LocalPath)
			s.mu.Lock()
			s.updatedCount++
			s.mu.Unlock()
		}
		s.incrementProcessed()
	}

	for i, item := range newLocalItems {
		if ctx.Err() != nil {
			s.finishCancelled()
			return
		}

		s.mu.Lock()
		s.currentItem = item.FolderName
		s.mu.Unlock()

		if !prov.SupportsOnlineSearch() {
			meta, inspectErr := prov.InspectLocalFolder(ctx, lib.MediaType, item.LocalPath)
			if inspectErr != nil || meta == nil {
				msg := "Lokale Erfassung fehlgeschlagen"
				if inspectErr != nil {
					msg = inspectErr.Error()
				}
				s.addLog("[FEHLER] '%s': %s", item.FolderName, msg)
				s.appendUnmatched(model.UnmatchedEntry{
					FolderName: item.FolderName,
					SearchTerm: item.SearchTerm,
					StatusMsg:  msg,
					IsError:    true,
				})
			} else if saveErr := s.saveMetadata(ctx, mediaStore, prov, lib, item.FolderName, meta); saveErr != nil {
				s.addLog("[FEHLER] Speichern '%s': %v", item.FolderName, saveErr)
			} else {
				s.addLog("[ERFASST] '%s' -> %s", item.FolderName, meta.Title)
				s.mu.Lock()
				s.addedCount++
				s.mu.Unlock()
			}
			s.incrementProcessed()
			continue
		}

		searchTerm := item.SearchTerm
		s.addLog("[SUCHE] '%s' -> '%s' (%s)", item.FolderName, searchTerm, prov.DisplayName())

		candidates, searchErr := prov.Search(ctx, lib.MediaType, searchTerm, apiKey)
		if searchErr != nil {
			if errors.Is(searchErr, context.Canceled) {
				s.finishCancelled()
				return
			}
			s.addLog("  -> API-Fehler: %v (auf Abschlussliste)", searchErr)
			s.appendUnmatched(model.UnmatchedEntry{
				FolderName: item.FolderName,
				SearchTerm: searchTerm,
				WebSearch:  item.WebSearchURL,
				StatusMsg:  fmt.Sprintf("API-Fehler: %v", searchErr),
				IsError:    true,
			})
			s.incrementProcessed()
			if i < len(newLocalItems)-1 && !s.sleepWithCancel(ctx, delay) {
				s.finishCancelled()
				return
			}
			continue
		}

		if len(candidates) == 0 {
			s.addLog("  -> Keine Treffer gefunden (auf Abschlussliste).")
			s.appendUnmatched(model.UnmatchedEntry{
				FolderName: item.FolderName,
				SearchTerm: searchTerm,
				WebSearch:  item.WebSearchURL,
			})
			s.incrementProcessed()
			if i < len(newLocalItems)-1 && !s.sleepWithCancel(ctx, delay) {
				s.finishCancelled()
				return
			}
			continue
		}

		var chosen *model.MetadataCandidate
		if len(candidates) == 1 {
			chosen = &candidates[0]
			s.addLog("  -> Eindeutiger Treffer: %s (ID: %s)", chosen.Title, chosen.ExternalID)
		} else {
			s.addLog("  -> %d Treffer gefunden, warte auf Auswahl im Browser...", len(candidates))
			s.mu.Lock()
			s.selectFolder = item.FolderName
			s.selectSearchTerm = searchTerm
			s.candidates = candidates
			s.phase = model.PhaseSelecting
			s.mu.Unlock()

			var chosenID string
			select {
			case <-ctx.Done():
				s.finishCancelled()
				return
			case chosenID = <-s.selectChan:
			}

			s.mu.Lock()
			s.phase = model.PhaseScanning
			s.selectFolder = ""
			s.selectSearchTerm = ""
			s.candidates = nil
			s.mu.Unlock()

			if strings.TrimSpace(chosenID) == "" || chosenID == "0" {
				s.addLog("  -> Auf Abschlussliste verschoben.")
				s.appendUnmatched(model.UnmatchedEntry{
					FolderName: item.FolderName,
					SearchTerm: searchTerm,
					WebSearch:  item.WebSearchURL,
				})
				s.incrementProcessed()
				continue
			}

			for idx := range candidates {
				if candidates[idx].ExternalID == chosenID {
					chosen = &candidates[idx]
					break
				}
			}
			if chosen == nil {
				s.addLog("  -> Ungültige Auswahl (%s), auf Abschlussliste verschoben.", chosenID)
				s.appendUnmatched(model.UnmatchedEntry{
					FolderName: item.FolderName,
					SearchTerm: searchTerm,
					WebSearch:  item.WebSearchURL,
				})
				s.incrementProcessed()
				continue
			}
		}

		meta := chosen.Raw
		if meta == nil {
			var fetchErr error
			meta, fetchErr = prov.FetchByExternalID(ctx, lib.MediaType, chosen.ExternalID, apiKey)
			if fetchErr != nil {
				s.addLog("  -> Detail-Abruf fehlgeschlagen: %v (auf Abschlussliste)", fetchErr)
				s.appendUnmatched(model.UnmatchedEntry{
					FolderName: item.FolderName,
					SearchTerm: searchTerm,
					WebSearch:  item.WebSearchURL,
					StatusMsg:  fmt.Sprintf("Abruf-Fehler: %v", fetchErr),
					IsError:    true,
				})
				s.incrementProcessed()
				continue
			}
		}

		if saveErr := s.saveMetadata(ctx, mediaStore, prov, lib, item.FolderName, meta); saveErr != nil {
			s.addLog("  -> Fehler beim Speichern: %v (auf Abschlussliste)", saveErr)
			s.appendUnmatched(model.UnmatchedEntry{
				FolderName: item.FolderName,
				SearchTerm: searchTerm,
				WebSearch:  item.WebSearchURL,
				StatusMsg:  fmt.Sprintf("Speicherfehler: %v", saveErr),
				IsError:    true,
			})
		} else {
			s.addLog("  -> Gespeichert: %s (ID: %s)", meta.Title, meta.ExternalID)
			s.mu.Lock()
			s.addedCount++
			s.mu.Unlock()
		}

		s.incrementProcessed()
		if i < len(newLocalItems)-1 && !s.sleepWithCancel(ctx, delay) {
			s.finishCancelled()
			return
		}
	}

	s.mu.Lock()
	s.currentItem = ""
	unmatchedCount := len(s.unmatched)
	if unmatchedCount > 0 {
		s.phase = model.PhaseUnmatched
	} else {
		s.phase = model.PhaseIdle
	}
	s.mu.Unlock()

	if unmatchedCount > 0 {
		s.addLog("=== Scan beendet. %d offene Einträge warten auf manuelle ID-Eingabe. ===", unmatchedCount)
	} else {
		s.addLog("=== Scan abgeschlossen! Alle neuen/geänderten Einträge verarbeitet. ===")
	}
}

func (s *Service) saveMetadata(ctx context.Context, mediaStore MediaStore, prov provider.MetadataProvider, lib model.Library, folderName string, meta *model.MediaMetadata) error {
	fullPath := filepath.Join(lib.RootPath, folderName)
	if absPath, err := filepath.Abs(fullPath); err == nil {
		fullPath = absPath
	}

	item := model.MediaItem{
		LibraryID:      lib.ID,
		MediaType:      lib.MediaType,
		FolderName:     folderName,
		FolderPath:     fullPath,
		ExternalSource: meta.ExternalSource,
		ExternalID:     meta.ExternalID,
		ExternalURL:    meta.ExternalURL,
		Title:          meta.Title,
		TitleEnglish:   meta.TitleEnglish,
		TitleNative:    meta.TitleNative,
		Description:    meta.Description,
		UnitCount:      meta.UnitCount,
		Score:          meta.Score,
		Year:           meta.Year,
		Status:         meta.Status,
		Extra:          meta.Extra,
		CoverURL:       meta.CoverURL,
		MetaItems:      meta.MetaItems,
	}

	coverBytes := meta.CoverBytes
	if len(coverBytes) == 0 && meta.CoverURL != "" {
		coverBytes, _ = prov.DownloadCover(ctx, meta.CoverURL)
	}

	_, cacheDir := s.currentFFmpegAndCache()
	var scannedFiles []model.MediaFile
	var scannedErr error
	hasScannedFiles := false

	if len(coverBytes) == 0 && lib.MediaType != model.MediaTypeGallery && lib.MediaType != model.MediaTypeGame {
		existing, getErr := mediaStore.GetByFolderName(ctx, lib.ID, folderName)
		alreadyHasCover := getErr == nil && existing != nil && existing.HasCover
		if !alreadyHasCover {
			ffmpegBin, _ := s.currentFFmpegAndCache()
			if ffmpegBin != "" {
				scannedFiles, scannedErr = s.scanAndMergeCachedThumbnails(lib.MediaType, fullPath, cacheDir)
				hasScannedFiles = true
				if scannedErr == nil {
					if firstVid := firstVideoFilePath(scannedFiles); firstVid != "" {
						if jpg, genErr := s.ThumbGenerator().ExtractJPEG(ctx, ffmpegBin, firstVid); genErr == nil && len(jpg) > 0 {
							coverBytes = jpg
							s.addLog("[COVER ERZEUGT] '%s' via ffmpeg", folderName)
						}
					}
				}
			}
		}
	}

	if err := mediaStore.Upsert(ctx, &item, coverBytes); err != nil {
		return err
	}
	if hasScannedFiles {
		if scannedErr == nil {
			if saved, err := mediaStore.GetByFolderName(ctx, lib.ID, folderName); err == nil && saved != nil {
				_ = mediaStore.ReplaceFiles(ctx, saved.ID, scannedFiles)
			}
		}
	} else {
		s.syncFolderFilesBestEffort(ctx, mediaStore, lib.MediaType, fullPath, lib.ID, folderName)
	}
	return nil
}

func (s *Service) syncFolderFilesBestEffort(ctx context.Context, mediaStore MediaStore, mediaType model.MediaType, folderPath string, libraryID int64, folderName string) {
	saved, err := mediaStore.GetByFolderName(ctx, libraryID, folderName)
	if err != nil || saved == nil {
		return
	}
	_, cacheDir := s.currentFFmpegAndCache()
	files, scanErr := s.scanAndMergeCachedThumbnails(mediaType, folderPath, cacheDir)
	if scanErr != nil {
		return
	}
	_ = mediaStore.ReplaceFiles(ctx, saved.ID, files)
}

func (s *Service) scanAndMergeCachedThumbnails(mediaType model.MediaType, targetPath, cacheDir string) ([]model.MediaFile, error) {
	files, err := ScanFolderMediaFiles(mediaType, targetPath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cacheDir) != "" {
		for i := range files {
			if files[i].FileKind == "video" && !files[i].HasThumbnail() {
				if cached := thumbgen.LookupCached(cacheDir, files[i].FilePath); cached != "" {
					files[i].ThumbnailPath = cached
				}
			}
		}
	}
	return files, nil
}

func firstVideoFilePath(files []model.MediaFile) string {
	for _, f := range files {
		if f.FileKind == "video" && strings.TrimSpace(f.FilePath) != "" {
			return f.FilePath
		}
	}
	return ""
}

func (s *Service) appendUnmatched(entry model.UnmatchedEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unmatched = append(s.unmatched, entry)
}

func (s *Service) incrementProcessed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.processed++
}

func (s *Service) sleepWithCancel(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Service) finishCancelled() {
	s.mu.Lock()
	s.phase = model.PhaseIdle
	s.currentItem = ""
	s.selectFolder = ""
	s.selectSearchTerm = ""
	s.candidates = nil
	s.mu.Unlock()
	s.addLog("=== Scan vom Benutzer abgebrochen. ===")
}

// SubmitSelection submits the user's choice during PhaseSelecting ("" or "0" moves to unmatched list).
func (s *Service) SubmitSelection(externalID string) {
	s.mu.Lock()
	isSelecting := s.phase == model.PhaseSelecting
	s.mu.Unlock()
	if !isSelecting {
		return
	}
	select {
	case s.selectChan <- strings.TrimSpace(externalID):
	default:
	}
}

// CancelScan cancels an in-progress scan or selection prompt.
func (s *Service) CancelScan() {
	s.mu.Lock()
	cancel := s.scanCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ResolveBatch processes all non-empty manual external IDs/URLs submitted for unmatched folders.
func (s *Service) ResolveBatch(ctx context.Context, inputs map[string]string) (resolvedCount int, errCount int, err error) {
	s.mu.Lock()
	if s.phase != model.PhaseUnmatched {
		s.mu.Unlock()
		return 0, 0, errors.New("Keine offenen Einträge zur Nachbearbeitung aktiv")
	}
	libraryID := s.libraryID
	delay := s.requestDelay
	entries := make([]model.UnmatchedEntry, len(s.unmatched))
	copy(entries, s.unmatched)
	s.phase = model.PhaseProcessing
	s.mu.Unlock()

	lib, prov, apiKey, mediaStore, resErr := s.resolveLibraryAndProvider(ctx, libraryID)
	if resErr != nil {
		s.mu.Lock()
		s.phase = model.PhaseUnmatched
		s.mu.Unlock()
		return 0, 0, resErr
	}

	defer func() {
		s.mu.Lock()
		allResolved := len(s.unmatched) > 0
		for _, item := range s.unmatched {
			if !item.Resolved {
				allResolved = false
				break
			}
		}
		if allResolved {
			s.phase = model.PhaseIdle
			s.unmatched = nil
		} else {
			s.phase = model.PhaseUnmatched
		}
		s.mu.Unlock()
	}()

	apiCalls := 0
	for idx := range entries {
		entry := &entries[idx]
		if entry.Resolved {
			continue
		}
		rawInput, hasInput := inputs[entry.FolderName]
		trimmed := strings.TrimSpace(rawInput)
		if !hasInput || trimmed == "" {
			continue
		}

		entry.ManualInput = trimmed
		if apiCalls > 0 && delay > 0 {
			if !s.sleepWithCancel(ctx, delay) {
				return resolvedCount, errCount, ctx.Err()
			}
		}
		apiCalls++

		meta, fetchErr := prov.FetchByExternalID(ctx, lib.MediaType, trimmed, apiKey)
		if fetchErr != nil {
			entry.StatusMsg = fetchErr.Error()
			entry.IsError = true
			errCount++
			s.updateUnmatchedItem(idx, *entry)
			continue
		}

		if saveErr := s.saveMetadata(ctx, mediaStore, prov, *lib, entry.FolderName, meta); saveErr != nil {
			entry.StatusMsg = fmt.Sprintf("Datenbankfehler: %v", saveErr)
			entry.IsError = true
			errCount++
			s.updateUnmatchedItem(idx, *entry)
			continue
		}

		entry.Resolved = true
		entry.IsError = false
		entry.StatusMsg = fmt.Sprintf("Gespeichert: %s (ID: %s)", meta.Title, meta.ExternalID)
		resolvedCount++
		s.updateUnmatchedItem(idx, *entry)

		s.mu.Lock()
		s.addedCount++
		s.mu.Unlock()
		s.addLog("[NACHGETRAGEN] '%s' -> %s (ID: %s)", entry.FolderName, meta.Title, meta.ExternalID)
	}

	return resolvedCount, errCount, nil
}

func (s *Service) updateUnmatchedItem(idx int, updated model.UnmatchedEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx >= 0 && idx < len(s.unmatched) && s.unmatched[idx].FolderName == updated.FolderName {
		s.unmatched[idx] = updated
	}
}

// FinishUnmatched closes the unmatched post-processing phase and returns to PhaseIdle.
func (s *Service) FinishUnmatched() {
	s.mu.Lock()
	if s.phase == model.PhaseUnmatched {
		s.phase = model.PhaseIdle
		s.unmatched = nil
	}
	s.mu.Unlock()
	s.addLog("=== Nachbearbeitung abgeschlossen. ===")
}

// StartMetaBackfill fetches genres/tags from the library's provider for DB items without meta items.
func (s *Service) StartMetaBackfill(libraryID int64) error {
	lib, prov, apiKey, mediaStore, err := s.resolveLibraryAndProvider(context.Background(), libraryID)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.phase == model.PhaseScanning || s.phase == model.PhaseSelecting || s.phase == model.PhaseProcessing {
		s.mu.Unlock()
		return errors.New("Es läuft bereits ein Scan")
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.scanCancel = cancel
	s.libraryID = lib.ID
	s.libraryName = lib.Name
	s.phase = model.PhaseScanning
	s.currentItem = "Suche Einträge ohne Tags..."
	s.processed = 0
	s.total = 0
	s.addedCount = 0
	s.updatedCount = 0
	s.skippedCount = 0
	s.selectFolder = ""
	s.selectSearchTerm = ""
	s.candidates = nil
	s.unmatched = nil
	s.lastError = ""
	delay := s.requestDelay
	s.mu.Unlock()

	s.addLog("=== Tag-Nachladen gestartet (%s) ===", lib.Name)
	go s.runMetaBackfill(ctx, *lib, prov, apiKey, mediaStore, delay)
	return nil
}

func (s *Service) runMetaBackfill(ctx context.Context, lib model.Library, prov provider.MetadataProvider, apiKey string, mediaStore MediaStore, delay time.Duration) {
	defer func() {
		s.mu.Lock()
		if s.scanCancel != nil {
			s.scanCancel()
			s.scanCancel = nil
		}
		s.mu.Unlock()
	}()

	all, err := mediaStore.ListByLibrary(ctx, lib.ID)
	if err != nil {
		s.addLog("Datenbankfehler: %v", err)
		s.mu.Lock()
		s.lastError = fmt.Sprintf("Datenbankfehler: %v", err)
		s.phase = model.PhaseIdle
		s.currentItem = ""
		s.mu.Unlock()
		return
	}

	var targets []model.MediaItem
	for _, m := range all {
		if m.ExternalID != "" && len(m.MetaItems) == 0 {
			targets = append(targets, m)
		}
	}

	s.mu.Lock()
	s.total = len(targets)
	s.skippedCount = len(all) - len(targets)
	s.mu.Unlock()

	if len(targets) == 0 {
		s.mu.Lock()
		s.phase = model.PhaseIdle
		s.currentItem = ""
		s.mu.Unlock()
		s.addLog("=== Alle Einträge besitzen bereits Genres/Tags. ===")
		return
	}

	for i, m := range targets {
		if ctx.Err() != nil {
			s.finishCancelled()
			return
		}
		s.mu.Lock()
		s.currentItem = m.FolderName
		s.mu.Unlock()

		meta, fetchErr := prov.FetchByExternalID(ctx, lib.MediaType, m.ExternalID, apiKey)
		if fetchErr != nil {
			if errors.Is(fetchErr, context.Canceled) {
				s.finishCancelled()
				return
			}
			s.addLog("[FEHLER] '%s' (ID %s): %v", m.FolderName, m.ExternalID, fetchErr)
		} else if saveErr := mediaStore.ReplaceMetaItems(ctx, m.ID, meta.MetaItems); saveErr != nil {
			s.addLog("[FEHLER] Speichern für '%s': %v", m.FolderName, saveErr)
		} else {
			s.addLog("[TAGS GELADEN] '%s': %d Einträge", m.FolderName, len(meta.MetaItems))
			s.mu.Lock()
			s.updatedCount++
			s.mu.Unlock()
		}

		s.incrementProcessed()
		if i < len(targets)-1 && !s.sleepWithCancel(ctx, delay) {
			s.finishCancelled()
			return
		}
	}

	s.mu.Lock()
	s.phase = model.PhaseIdle
	s.currentItem = ""
	s.mu.Unlock()
	s.addLog("=== Tag-Nachladen abgeschlossen! ===")
}

// StartFileScan launches a purely local scan of media files across all DB items in libraryID.
func (s *Service) StartFileScan(libraryID int64) error {
	lib, _, _, mediaStore, err := s.resolveLibraryAndProvider(context.Background(), libraryID)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.phase == model.PhaseScanning || s.phase == model.PhaseSelecting || s.phase == model.PhaseProcessing {
		s.mu.Unlock()
		return errors.New("Es läuft bereits ein Scan")
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.scanCancel = cancel
	s.libraryID = lib.ID
	s.libraryName = lib.Name
	s.phase = model.PhaseScanning
	s.currentItem = "Initialisiere Datei-Scan..."
	s.processed = 0
	s.total = 0
	s.addedCount = 0
	s.updatedCount = 0
	s.skippedCount = 0
	s.selectFolder = ""
	s.selectSearchTerm = ""
	s.candidates = nil
	s.unmatched = nil
	s.lastError = ""
	s.mu.Unlock()

	s.addLog("=== Lokaler Datei-Scan gestartet für '%s' (%s) ===", lib.Name, lib.RootPath)
	go s.runFileScan(ctx, *lib, mediaStore)
	return nil
}

func (s *Service) runFileScan(ctx context.Context, lib model.Library, mediaStore MediaStore) {
	defer func() {
		s.mu.Lock()
		if s.scanCancel != nil {
			s.scanCancel()
			s.scanCancel = nil
		}
		s.mu.Unlock()
	}()

	all, err := mediaStore.ListByLibrary(ctx, lib.ID)
	if err != nil {
		s.addLog("Datenbankfehler: %v", err)
		s.mu.Lock()
		s.lastError = fmt.Sprintf("Datenbankfehler: %v", err)
		s.phase = model.PhaseIdle
		s.currentItem = ""
		s.mu.Unlock()
		return
	}

	s.mu.Lock()
	s.total = len(all)
	s.mu.Unlock()

	if len(all) == 0 {
		s.mu.Lock()
		s.phase = model.PhaseIdle
		s.currentItem = ""
		s.mu.Unlock()
		s.addLog("=== Keine Einträge in dieser Bibliothek vorhanden. ===")
		return
	}

	for _, item := range all {
		if ctx.Err() != nil {
			s.finishCancelled()
			return
		}
		s.mu.Lock()
		s.currentItem = item.FolderName
		s.mu.Unlock()

		folderPath := filepath.Join(lib.RootPath, item.FolderName)
		_, cacheDir := s.currentFFmpegAndCache()
		files, scanErr := s.scanAndMergeCachedThumbnails(lib.MediaType, folderPath, cacheDir)
		if scanErr != nil {
			s.addLog("[ÜBERSPRUNGEN] '%s': %v", item.FolderName, scanErr)
			s.mu.Lock()
			s.skippedCount++
			s.mu.Unlock()
		} else if saveErr := mediaStore.ReplaceFiles(ctx, item.ID, files); saveErr != nil {
			s.addLog("[FEHLER] '%s': %v", item.FolderName, saveErr)
		} else {
			s.addLog("[DATEIEN] '%s': %d Datei(en) erfasst.", item.FolderName, len(files))
			s.mu.Lock()
			s.updatedCount++
			s.mu.Unlock()
		}
		s.incrementProcessed()
	}

	s.mu.Lock()
	s.phase = model.PhaseIdle
	s.currentItem = ""
	s.mu.Unlock()
	s.addLog("=== Datei-Scan abgeschlossen! ===")
}

// ResolveSingleFolder resolves a single local folder directly from the management view using an external ID/URL.
func (s *Service) ResolveSingleFolder(ctx context.Context, libraryID int64, folderName, rawInput string) (*model.MediaItem, error) {
	folderName = strings.TrimSpace(folderName)
	if folderName == "" {
		return nil, errors.New("Ordnername darf nicht leer sein")
	}

	lib, prov, apiKey, mediaStore, err := s.resolveLibraryAndProvider(ctx, libraryID)
	if err != nil {
		return nil, err
	}

	meta, err := prov.FetchByExternalID(ctx, lib.MediaType, rawInput, apiKey)
	if err != nil {
		return nil, err
	}

	if err := s.saveMetadata(ctx, mediaStore, prov, *lib, folderName, meta); err != nil {
		return nil, err
	}

	s.addLog("[MANUELL ZUGEORDNET] '%s' -> %s (ID: %s)", folderName, meta.Title, meta.ExternalID)
	return mediaStore.GetByFolderName(ctx, lib.ID, folderName)
}

// ResolveFolderLocally inspects a single local folder or movie file inside an existing library (even if configured with an online provider).
func (s *Service) ResolveFolderLocally(ctx context.Context, libraryID int64, folderName string) (*model.MediaItem, error) {
	folderName = strings.TrimSpace(folderName)
	if folderName == "" {
		return nil, errors.New("Name darf nicht leer sein")
	}

	lib, prov, _, mediaStore, err := s.resolveLibraryAndProvider(ctx, libraryID)
	if err != nil {
		return nil, err
	}

	localProv := prov
	if localProv.SupportsOnlineSearch() {
		localProv = s.localProviderForMediaType(lib.MediaType)
	}

	localPath := filepath.Join(lib.RootPath, folderName)
	if absPath, absErr := filepath.Abs(localPath); absErr == nil {
		localPath = absPath
	}
	if _, statErr := os.Stat(localPath); statErr != nil {
		return nil, fmt.Errorf("Lokaler Pfad '%s' nicht gefunden: %w", localPath, statErr)
	}

	meta, err := localProv.InspectLocalFolder(ctx, lib.MediaType, localPath)
	if err != nil || meta == nil {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("Lokale Erfassung lieferte keine Metadaten")
	}

	if err := s.saveMetadata(ctx, mediaStore, localProv, *lib, folderName, meta); err != nil {
		return nil, err
	}

	s.addLog("[LOKAL ÜBERNOMMEN] '%s' -> %s", folderName, meta.Title)
	return mediaStore.GetByFolderName(ctx, lib.ID, folderName)
}

// ResolveUnmatchedLocally resolves an unmatched entry in the active scan locally without online metadata.
func (s *Service) ResolveUnmatchedLocally(ctx context.Context, folderName string) error {
	folderName = strings.TrimSpace(folderName)
	if folderName == "" {
		return errors.New("Ordnername darf nicht leer sein")
	}

	s.mu.Lock()
	phase := s.phase
	libID := s.libraryID
	targetIdx := -1
	var entry model.UnmatchedEntry
	for i, u := range s.unmatched {
		if u.FolderName == folderName {
			targetIdx = i
			entry = u
			break
		}
	}
	s.mu.Unlock()

	if phase != model.PhaseUnmatched || libID <= 0 {
		return errors.New("Keine offene Nachbearbeitung aktiv")
	}
	if targetIdx < 0 {
		return fmt.Errorf("Offener Eintrag '%s' nicht gefunden", folderName)
	}

	item, err := s.ResolveFolderLocally(ctx, libID, folderName)
	if err != nil {
		entry.IsError = true
		entry.StatusMsg = err.Error()
		s.updateUnmatchedItem(targetIdx, entry)
		return err
	}

	entry.Resolved = true
	entry.IsError = false
	entry.StatusMsg = fmt.Sprintf("Lokal übernommen (%s)", item.DisplayTitle())
	s.updateUnmatchedItem(targetIdx, entry)

	s.mu.Lock()
	s.addedCount++
	allResolved := true
	for _, u := range s.unmatched {
		if !u.Resolved {
			allResolved = false
			break
		}
	}
	if allResolved && s.phase == model.PhaseUnmatched {
		s.phase = model.PhaseIdle
		s.unmatched = nil
	}
	s.mu.Unlock()

	return nil
}

func (s *Service) localProviderForMediaType(mediaType model.MediaType) provider.MetadataProvider {
	switch mediaType {
	case model.MediaTypeGallery:
		if s.registry != nil {
			if p, ok := s.registry.Get("local_gallery"); ok {
				return p
			}
		}
		return provider.NewLocalGalleryProvider()
	case model.MediaTypeGame:
		if s.registry != nil {
			if p, ok := s.registry.Get("local_game"); ok {
				return p
			}
		}
		return provider.NewLocalGameProvider()
	default:
		if s.registry != nil {
			if p, ok := s.registry.Get("local_video"); ok {
				return p
			}
		}
		return provider.NewLocalVideoProvider()
	}
}

// RefreshItem re-fetches metadata and cover art for an existing DB item.
func (s *Service) RefreshItem(ctx context.Context, id int64) (*model.MediaItem, error) {
	s.mu.Lock()
	mediaStore := s.mediaStore
	s.mu.Unlock()
	if mediaStore == nil {
		return nil, errors.New("Datenbank ist nicht geöffnet")
	}

	existing, err := mediaStore.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	lib, prov, apiKey, mediaStore, err := s.resolveLibraryAndProvider(ctx, existing.LibraryID)
	if err != nil {
		return nil, err
	}

	isLocalItem := !prov.SupportsOnlineSearch() ||
		existing.ExternalSource == "local_video" ||
		existing.ExternalSource == "local_gallery" ||
		existing.ExternalSource == "local_game"

	var (
		meta     *model.MediaMetadata
		usedProv provider.MetadataProvider = prov
	)
	if isLocalItem {
		if usedProv.SupportsOnlineSearch() {
			usedProv = s.localProviderForMediaType(lib.MediaType)
		}
		localPath := existing.FolderPath
		if strings.TrimSpace(localPath) == "" {
			localPath = filepath.Join(lib.RootPath, existing.FolderName)
		} else if _, statErr := os.Stat(localPath); statErr != nil {
			localPath = filepath.Join(lib.RootPath, existing.FolderName)
		}
		meta, err = usedProv.InspectLocalFolder(ctx, lib.MediaType, localPath)
		if err != nil {
			return nil, err
		}
		s.addLog("[LOKAL AKTUALISIERT] '%s'", existing.FolderName)
	} else {
		if strings.TrimSpace(existing.ExternalID) == "" {
			return nil, errors.New("Eintrag hat keine externe ID")
		}
		meta, err = prov.FetchByExternalID(ctx, lib.MediaType, existing.ExternalID, apiKey)
		if err != nil {
			return nil, err
		}
		s.addLog("[AKTUALISIERT] '%s' (ID: %s)", existing.FolderName, existing.ExternalID)
	}

	if err := s.saveMetadata(ctx, mediaStore, usedProv, *lib, existing.FolderName, meta); err != nil {
		return nil, err
	}

	return mediaStore.GetByID(ctx, id)
}

// ReassignItem updates an existing DB item to point to a different external ID or URL.
func (s *Service) ReassignItem(ctx context.Context, id int64, rawInput string) (*model.MediaItem, error) {
	s.mu.Lock()
	mediaStore := s.mediaStore
	s.mu.Unlock()
	if mediaStore == nil {
		return nil, errors.New("Datenbank ist nicht geöffnet")
	}

	existing, err := mediaStore.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	lib, prov, apiKey, mediaStore, err := s.resolveLibraryAndProvider(ctx, existing.LibraryID)
	if err != nil {
		return nil, err
	}

	meta, err := prov.FetchByExternalID(ctx, lib.MediaType, rawInput, apiKey)
	if err != nil {
		return nil, err
	}

	if err := s.saveMetadata(ctx, mediaStore, prov, *lib, existing.FolderName, meta); err != nil {
		return nil, err
	}

	s.addLog("[KORRIGIERT] '%s' -> %s (ID: %s)", existing.FolderName, meta.Title, meta.ExternalID)
	return mediaStore.GetByID(ctx, id)
}

// ScanFilesForItem scans the local directory of a single DB item and updates media_files.
func (s *Service) ScanFilesForItem(ctx context.Context, itemID int64) (int, error) {
	s.mu.Lock()
	mediaStore := s.mediaStore
	s.mu.Unlock()
	if mediaStore == nil {
		return 0, errors.New("Datenbank ist nicht geöffnet")
	}

	item, err := mediaStore.GetByID(ctx, itemID)
	if err != nil {
		return 0, err
	}

	lib, _, _, mediaStore, err := s.resolveLibraryAndProvider(ctx, item.LibraryID)
	if err != nil {
		return 0, err
	}

	targetDir := filepath.Join(lib.RootPath, item.FolderName)
	_, cacheDir := s.currentFFmpegAndCache()
	files, err := s.scanAndMergeCachedThumbnails(lib.MediaType, targetDir, cacheDir)
	if err != nil {
		return 0, fmt.Errorf("Ordner '%s' konnte nicht gelesen werden: %w", targetDir, err)
	}
	if err := mediaStore.ReplaceFiles(ctx, item.ID, files); err != nil {
		return 0, err
	}
	s.addLog("[DATEIEN] '%s': %d Datei(en) erfasst.", item.FolderName, len(files))
	return len(files), nil
}

// GenerateCoverFromVideo extracts a JPEG frame from the item's first video file and updates cover_blob.
func (s *Service) GenerateCoverFromVideo(ctx context.Context, itemID int64) error {
	s.mu.Lock()
	mediaStore := s.mediaStore
	s.mu.Unlock()
	if mediaStore == nil {
		return errors.New("Datenbank ist nicht geöffnet")
	}

	item, err := mediaStore.GetByID(ctx, itemID)
	if err != nil {
		return err
	}
	lib, _, _, mediaStore, err := s.resolveLibraryAndProvider(ctx, item.LibraryID)
	if err != nil {
		return err
	}

	ffmpegBin, cacheDir := s.currentFFmpegAndCache()
	if ffmpegBin == "" {
		return errors.New("ffmpeg nicht gefunden. Bitte ffmpeg im Programmverzeichnis ablegen oder in der Konfiguration angeben.")
	}

	files, _ := mediaStore.ListFilesByMediaID(ctx, item.ID)
	if len(files) == 0 {
		targetPath := filepath.Join(lib.RootPath, item.FolderName)
		scanned, scanErr := s.scanAndMergeCachedThumbnails(lib.MediaType, targetPath, cacheDir)
		if scanErr != nil {
			return fmt.Errorf("Ordner '%s' konnte nicht gelesen werden: %w", targetPath, scanErr)
		}
		files = scanned
		if len(files) > 0 {
			_ = mediaStore.ReplaceFiles(ctx, item.ID, files)
		}
	}

	videoPath := firstVideoFilePath(files)
	if videoPath == "" {
		return errors.New("Keine Videodatei zum Erzeugen eines Covers gefunden.")
	}

	jpg, err := s.ThumbGenerator().ExtractJPEG(ctx, ffmpegBin, videoPath)
	if err != nil {
		return err
	}
	if err := mediaStore.UpdateCoverBlob(ctx, item.ID, jpg); err != nil {
		return err
	}
	s.addLog("[COVER ERZEUGT] '%s' via ffmpeg", item.FolderName)
	return nil
}

// GenerateThumbnailsForItem generates missing local cached thumbnails for all videos of itemID.
func (s *Service) GenerateThumbnailsForItem(ctx context.Context, itemID int64) (int, error) {
	s.mu.Lock()
	mediaStore := s.mediaStore
	s.mu.Unlock()
	if mediaStore == nil {
		return 0, errors.New("Datenbank ist nicht geöffnet")
	}

	item, err := mediaStore.GetByID(ctx, itemID)
	if err != nil {
		return 0, err
	}
	lib, _, _, mediaStore, err := s.resolveLibraryAndProvider(ctx, item.LibraryID)
	if err != nil {
		return 0, err
	}

	ffmpegBin, cacheDir := s.currentFFmpegAndCache()
	if ffmpegBin == "" {
		return 0, errors.New("ffmpeg nicht gefunden. Bitte ffmpeg im Programmverzeichnis ablegen oder in der Konfiguration angeben.")
	}

	targetPath := filepath.Join(lib.RootPath, item.FolderName)
	files, err := s.scanAndMergeCachedThumbnails(lib.MediaType, targetPath, cacheDir)
	if err != nil {
		return 0, fmt.Errorf("Ordner '%s' konnte nicht gelesen werden: %w", targetPath, err)
	}

	gen := s.ThumbGenerator()
	generated := 0
	for i := range files {
		if files[i].FileKind != "video" {
			continue
		}
		if files[i].HasThumbnail() {
			if info, statErr := os.Stat(files[i].ThumbnailPath); statErr == nil && !info.IsDir() {
				continue
			}
			files[i].ThumbnailPath = ""
		}
		thumbPath, genErr := gen.EnsureCachedThumbnail(ctx, ffmpegBin, cacheDir, files[i].FilePath)
		if genErr != nil {
			continue
		}
		files[i].ThumbnailPath = thumbPath
		generated++
	}

	if err := mediaStore.ReplaceFiles(ctx, item.ID, files); err != nil {
		return 0, err
	}
	if generated > 0 {
		s.addLog("[THUMBNAILS ERZEUGT] '%s': %d Thumbnail(s) erzeugt.", item.FolderName, generated)
	}
	return generated, nil
}

// DeleteItem removes a single media item from the database by id.
func (s *Service) DeleteItem(ctx context.Context, id int64) error {
	s.mu.Lock()
	mediaStore := s.mediaStore
	s.mu.Unlock()
	if mediaStore == nil {
		return errors.New("Datenbank ist nicht geöffnet")
	}

	existing, err := mediaStore.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if err := mediaStore.DeleteByID(ctx, id); err != nil {
		return err
	}
	s.addLog("[GELÖSCHT] '%s' aus Datenbank entfernt.", existing.FolderName)
	return nil
}

// PruneMissing deletes all DB items in libraryID whose local folder is missing, provided RootPath is reachable.
func (s *Service) PruneMissing(ctx context.Context, libraryID int64) (int64, error) {
	report, err := s.Compare(ctx, libraryID)
	if err != nil {
		return 0, err
	}
	if report.RootDirError != "" {
		return 0, fmt.Errorf("Verzeichnis nicht erreichbar (%s) – Bereinigung abgebrochen", report.RootDirError)
	}

	var missing []string
	for _, item := range report.Items {
		if item.Status == model.StatusMissingLocal {
			missing = append(missing, item.FolderName)
		}
	}
	if len(missing) == 0 {
		return 0, nil
	}

	s.mu.Lock()
	mediaStore := s.mediaStore
	s.mu.Unlock()

	deleted, err := mediaStore.DeleteByFolderNames(ctx, libraryID, missing)
	if err != nil {
		return 0, err
	}
	s.addLog("[BEREINIGT] %d lokal fehlende Einträge aus '%s' entfernt.", deleted, report.LibraryName)
	return deleted, nil
}
