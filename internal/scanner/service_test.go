package scanner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"media-indexer/internal/config"
	"media-indexer/internal/db"
	"media-indexer/internal/model"
	"media-indexer/internal/provider"
	"media-indexer/internal/thumbgen"
)

type mockProvider struct {
	searchFn    func(ctx context.Context, q string) ([]model.MetadataCandidate, error)
	fetchFn     func(ctx context.Context, rawID string) (*model.MediaMetadata, error)
	searchCalls atomic.Int32
	fetchCalls  atomic.Int32
}

func (m *mockProvider) ID() string                          { return "mock" }
func (m *mockProvider) DisplayName() string                 { return "MockProvider" }
func (m *mockProvider) SupportedTypes() []model.MediaType   { return []model.MediaType{model.MediaTypeAnime} }
func (m *mockProvider) SupportsOnlineSearch() bool          { return true }
func (m *mockProvider) RequiresAPIKey() bool                { return false }
func (m *mockProvider) CleanSearchTerm(s string) string     { return s }
func (m *mockProvider) SearchWebURL(q string) string        { return "https://example.com/?q=" + q }
func (m *mockProvider) Search(ctx context.Context, _ model.MediaType, q, _ string) ([]model.MetadataCandidate, error) {
	m.searchCalls.Add(1)
	if m.searchFn != nil {
		return m.searchFn(ctx, q)
	}
	return nil, nil
}
func (m *mockProvider) FetchByExternalID(ctx context.Context, _ model.MediaType, rawID, _ string) (*model.MediaMetadata, error) {
	m.fetchCalls.Add(1)
	if m.fetchFn != nil {
		return m.fetchFn(ctx, rawID)
	}
	return nil, errors.New("not found")
}
func (m *mockProvider) InspectLocalFolder(_ context.Context, _ model.MediaType, _ string) (*model.MediaMetadata, error) {
	return nil, nil
}
func (m *mockProvider) DownloadCover(_ context.Context, coverURL string) ([]byte, error) {
	if coverURL == "" {
		return nil, nil
	}
	return []byte("cover-bytes"), nil
}

func makeCandidate(id, title string) model.MetadataCandidate {
	meta := &model.MediaMetadata{
		ExternalSource: "mock",
		ExternalID:     id,
		ExternalURL:    "https://example.com/" + id,
		Title:          title,
		UnitCount:      12,
		Score:          8.2,
		Year:           2024,
		Status:         "FINISHED",
		CoverURL:       "https://img/" + id + ".jpg",
		MetaItems:      []model.MetaItem{{Type: model.MetaTypeGenre, Name: "Action"}},
	}
	return model.MetadataCandidate{
		ExternalID:  id,
		Title:       title,
		Year:        2024,
		UnitCount:   12,
		CoverURL:    meta.CoverURL,
		ExternalURL: meta.ExternalURL,
		Raw:         meta,
	}
}

func waitForPhase(t *testing.T, svc *Service, want ...model.ScanPhase) model.ScanSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc.Snapshot()
		for _, w := range want {
			if snap.Phase == w {
				return snap
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap := svc.Snapshot()
	t.Fatalf("timed out waiting for phase %v, current phase is %s (logs: %v)", want, snap.Phase, snap.Logs)
	return snap
}

func TestServiceRepeatableScanAndBatchResolve(t *testing.T) {
	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "animes")
	for _, folder := range []string{"UniqueShow", "AmbiguousShow", "MissingShow", "MovedShow"} {
		if err := os.MkdirAll(filepath.Join(rootDir, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	sqlDB, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	mediaRepo := db.NewMediaRepository(sqlDB)
	libRepo := db.NewLibraryRepository(sqlDB)
	ctx := context.Background()

	lib, err := libRepo.Create(ctx, model.Library{
		Name:      "Animes",
		MediaType: model.MediaTypeAnime,
		Provider:  "mock",
		RootPath:  rootDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := mediaRepo.Upsert(ctx, &model.MediaItem{
		LibraryID:  lib.ID,
		MediaType:  model.MediaTypeAnime,
		FolderName: "MovedShow",
		FolderPath: `D:\OldDrive\MovedShow`,
		ExternalID: "900",
		Title:      "Moved Show",
	}, nil); err != nil {
		t.Fatal(err)
	}

	mp := &mockProvider{
		searchFn: func(ctx context.Context, q string) ([]model.MetadataCandidate, error) {
			switch q {
			case "UniqueShow":
				return []model.MetadataCandidate{makeCandidate("101", "Unique Romaji")}, nil
			case "AmbiguousShow":
				return []model.MetadataCandidate{
					makeCandidate("201", "Ambiguous Option A"),
					makeCandidate("202", "Ambiguous Option B"),
				}, nil
			case "SecondRunShow":
				return []model.MetadataCandidate{makeCandidate("401", "Second Run Show")}, nil
			default:
				return nil, nil
			}
		},
		fetchFn: func(ctx context.Context, rawID string) (*model.MediaMetadata, error) {
			if rawID == "301" {
				c := makeCandidate("301", "Manually Resolved Show")
				return c.Raw, nil
			}
			return nil, errors.New("not found")
		},
	}

	reg := provider.NewRegistry(mp)
	svc := NewService(reg, mediaRepo, libRepo, func() config.Config { return config.Config{} })
	svc.SetRequestDelay(0)

	if err := svc.StartScan(lib.ID); err != nil {
		t.Fatalf("StartScan 1 failed: %v", err)
	}

	snap := waitForPhase(t, svc, model.PhaseSelecting)
	if snap.SelectFolder != "AmbiguousShow" || len(snap.Candidates) != 2 {
		t.Fatalf("unexpected selecting state: %+v", snap)
	}
	svc.SubmitSelection("202")

	snap = waitForPhase(t, svc, model.PhaseUnmatched)
	if len(snap.Unmatched) != 1 || snap.Unmatched[0].FolderName != "MissingShow" {
		t.Fatalf("unexpected unmatched entries: %+v", snap.Unmatched)
	}
	if snap.UpdatedCount != 1 || snap.AddedCount != 2 {
		t.Fatalf("unexpected counts after scan 1: updated=%d added=%d", snap.UpdatedCount, snap.AddedCount)
	}

	resolved, errCnt, err := svc.ResolveBatch(ctx, map[string]string{"MissingShow": "bad"})
	if err != nil || resolved != 0 || errCnt != 1 {
		t.Fatalf("expected 0 resolved, 1 error; got %d %d %v", resolved, errCnt, err)
	}

	resolved, errCnt, err = svc.ResolveBatch(ctx, map[string]string{"MissingShow": "301"})
	if err != nil || resolved != 1 || errCnt != 0 || svc.Snapshot().Phase != model.PhaseIdle {
		t.Fatalf("expected batch resolve to finish cleanly, got %d %d %v phase=%s", resolved, errCnt, err, svc.Snapshot().Phase)
	}

	callsBefore := mp.searchCalls.Load()
	if err := os.MkdirAll(filepath.Join(rootDir, "SecondRunShow"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := svc.StartScan(lib.ID); err != nil {
		t.Fatal(err)
	}
	snap2 := waitForPhase(t, svc, model.PhaseIdle)
	if snap2.AddedCount != 1 || snap2.SkippedCount != 4 || (mp.searchCalls.Load()-callsBefore) != 1 {
		t.Fatalf("unexpected scan 2 behavior: %+v calls=%d", snap2, mp.searchCalls.Load()-callsBefore)
	}
}

func TestServiceCancelBackfillAndDirectActions(t *testing.T) {
	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "animes")
	for _, folder := range []string{"MultiMatch", "DirectFolder", "NeedsTags"} {
		if err := os.MkdirAll(filepath.Join(rootDir, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(rootDir, "DirectFolder", "Ep01.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	sqlDB, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	mediaRepo := db.NewMediaRepository(sqlDB)
	libRepo := db.NewLibraryRepository(sqlDB)
	ctx := context.Background()

	lib, err := libRepo.Create(ctx, model.Library{
		Name:      "Animes",
		MediaType: model.MediaTypeAnime,
		Provider:  "mock",
		RootPath:  rootDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	mp := &mockProvider{
		searchFn: func(ctx context.Context, q string) ([]model.MetadataCandidate, error) {
			return []model.MetadataCandidate{makeCandidate("1", "Opt 1"), makeCandidate("2", "Opt 2")}, nil
		},
		fetchFn: func(ctx context.Context, rawID string) (*model.MediaMetadata, error) {
			return makeCandidate(rawID, "Fetched-"+rawID).Raw, nil
		},
	}

	svc := NewService(provider.NewRegistry(mp), mediaRepo, libRepo, nil)
	svc.SetRequestDelay(0)

	if err := svc.StartScan(lib.ID); err != nil {
		t.Fatal(err)
	}
	waitForPhase(t, svc, model.PhaseSelecting)
	svc.CancelScan()
	waitForPhase(t, svc, model.PhaseIdle)

	created, err := svc.ResolveSingleFolder(ctx, lib.ID, "DirectFolder", "77")
	if err != nil || created.ExternalID != "77" {
		t.Fatalf("ResolveSingleFolder failed: %v %+v", err, created)
	}
	if _, err := svc.RefreshItem(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	reassigned, err := svc.ReassignItem(ctx, created.ID, "88")
	if err != nil || reassigned.ExternalID != "88" {
		t.Fatalf("ReassignItem failed: %v %+v", err, reassigned)
	}
	count, err := svc.ScanFilesForItem(ctx, created.ID)
	if err != nil || count != 1 {
		t.Fatalf("ScanFilesForItem = (%d, %v), want (1, nil)", count, err)
	}

	// Add NeedsTags without MetaItems and run StartMetaBackfill
	if err := mediaRepo.Upsert(ctx, &model.MediaItem{
		LibraryID:  lib.ID,
		MediaType:  model.MediaTypeAnime,
		FolderName: "NeedsTags",
		FolderPath: filepath.Join(rootDir, "NeedsTags"),
		ExternalID: "55",
		Title:      "Needs Tags",
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.StartMetaBackfill(lib.ID); err != nil {
		t.Fatal(err)
	}
	snap := waitForPhase(t, svc, model.PhaseIdle)
	if snap.UpdatedCount != 1 {
		t.Fatalf("expected 1 backfilled item, got %+v", snap)
	}

	// Prune orphaned entry
	if err := mediaRepo.Upsert(ctx, &model.MediaItem{
		LibraryID:  lib.ID,
		MediaType:  model.MediaTypeAnime,
		FolderName: "Orphaned",
		FolderPath: filepath.Join(rootDir, "Orphaned"),
		ExternalID: "99",
		Title:      "Orphaned",
	}, nil); err != nil {
		t.Fatal(err)
	}
	pruned, err := svc.PruneMissing(ctx, lib.ID)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneMissing = (%d, %v), want (1, nil)", pruned, err)
	}
}

func TestServiceLocalGalleryScanAndRefresh(t *testing.T) {
	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "galleries")

	albumWithMeta := filepath.Join(rootDir, "Album One")
	albumNoMeta := filepath.Join(rootDir, "Album Two")
	if err := os.MkdirAll(albumWithMeta, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(albumNoMeta, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(albumWithMeta, "02.png"), []byte("png2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumWithMeta, "01.png"), []byte("png1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumWithMeta, "10.png"), []byte("png10"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumWithMeta, "meta.json"), []byte(`{
		"id": 4242,
		"title": {"english": "Gallery One", "japanese": "ギャラリー1"},
		"num_pages": 3,
		"tags": [{"type": "artist", "name": "Tester"}, {"type": "tag", "name": "Sketch"}]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumNoMeta, "img1.jpg"), []byte("jpg1"), 0o644); err != nil {
		t.Fatal(err)
	}

	sqlDB, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	mediaRepo := db.NewMediaRepository(sqlDB)
	libRepo := db.NewLibraryRepository(sqlDB)
	ctx := context.Background()

	lib, err := libRepo.Create(ctx, model.Library{
		Name:      "Galerien",
		MediaType: model.MediaTypeGallery,
		Provider:  "local_gallery",
		RootPath:  rootDir,
	})
	if err != nil {
		t.Fatal(err)
	}

	svc := NewService(provider.NewRegistry(provider.NewLocalGalleryProvider()), mediaRepo, libRepo, nil)
	svc.SetRequestDelay(0)

	if err := svc.StartScan(lib.ID); err != nil {
		t.Fatal(err)
	}
	snap := waitForPhase(t, svc, model.PhaseIdle)
	if snap.AddedCount != 2 || snap.LastError != "" {
		t.Fatalf("unexpected gallery scan snapshot: %+v", snap)
	}

	item1, err := mediaRepo.GetByFolderName(ctx, lib.ID, "Album One")
	if err != nil || item1.ExternalID != "4242" || item1.TitleEnglish != "Gallery One" || item1.UnitCount != 3 || !item1.HasCover {
		t.Fatalf("unexpected Album One item: %+v err=%v", item1, err)
	}
	files1, err := mediaRepo.ListFilesByMediaID(ctx, item1.ID)
	if err != nil || len(files1) != 3 || files1[0].FileName != "01.png" || files1[1].FileName != "02.png" || files1[2].FileName != "10.png" {
		t.Fatalf("unexpected sorted gallery files: %+v err=%v", files1, err)
	}

	// Update Album Two without ExternalID and verify RefreshItem re-inspects locally.
	if err := os.WriteFile(filepath.Join(albumNoMeta, "img2.jpg"), []byte("jpg2"), 0o644); err != nil {
		t.Fatal(err)
	}
	item2, err := mediaRepo.GetByFolderName(ctx, lib.ID, "Album Two")
	if err != nil {
		t.Fatal(err)
	}
	refreshed2, err := svc.RefreshItem(ctx, item2.ID)
	if err != nil {
		t.Fatalf("RefreshItem on local gallery failed: %v", err)
	}
	if refreshed2.UnitCount != 2 {
		t.Fatalf("expected UnitCount 2 after local refresh, got %d", refreshed2.UnitCount)
	}
}

func TestServiceLocalVideoSingleMovieAndLocalFallback(t *testing.T) {
	tmp := t.TempDir()
	videoRoot := filepath.Join(tmp, "videos")
	lpDir := filepath.Join(videoRoot, "Gronkh - Skyrim")
	if err := os.MkdirAll(lpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Gronkh - Skyrim S01E001.mp4", "Gronkh - Skyrim S01E001-thumb.jpg", "cover.jpg"} {
		if err := os.WriteFile(filepath.Join(lpDir, f), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	movieRoot := filepath.Join(tmp, "movies")
	if err := os.MkdirAll(movieRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movieRoot, "Indie Film.mkv"), []byte("mkv"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movieRoot, "Indie Film-thumb.jpg"), []byte("thumb"), 0o644); err != nil {
		t.Fatal(err)
	}

	sqlDB, err := db.Open(filepath.Join(tmp, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	mediaRepo := db.NewMediaRepository(sqlDB)
	libRepo := db.NewLibraryRepository(sqlDB)
	ctx := context.Background()

	vidLib, err := libRepo.Create(ctx, model.Library{
		Name:      "Videos",
		MediaType: model.MediaTypeVideo,
		Provider:  "local_video",
		RootPath:  videoRoot,
	})
	if err != nil {
		t.Fatal(err)
	}

	onlineMovieLib, err := libRepo.Create(ctx, model.Library{
		Name:      "Filme",
		MediaType: model.MediaTypeMovie,
		Provider:  "mock",
		RootPath:  movieRoot,
	})
	if err != nil {
		t.Fatal(err)
	}

	mp := &mockProvider{}
	svc := NewService(provider.NewRegistry(mp, provider.NewLocalVideoProvider()), mediaRepo, libRepo, nil)
	svc.SetRequestDelay(0)

	// 1. Scan local_video library
	if err := svc.StartScan(vidLib.ID); err != nil {
		t.Fatal(err)
	}
	snap := waitForPhase(t, svc, model.PhaseIdle)
	if snap.AddedCount != 1 {
		t.Fatalf("expected 1 added video folder, got %+v", snap)
	}
	lpItem, err := mediaRepo.GetByFolderName(ctx, vidLib.ID, "Gronkh - Skyrim")
	if err != nil || !lpItem.HasCover {
		t.Fatalf("unexpected LP item: %+v err=%v", lpItem, err)
	}
	lpFiles, err := mediaRepo.ListFilesByMediaID(ctx, lpItem.ID)
	if err != nil || len(lpFiles) != 1 || lpFiles[0].SeasonNumber != 1 || lpFiles[0].SortIndex != 1 || lpFiles[0].ThumbnailPath == "" {
		t.Fatalf("unexpected LP files: %+v err=%v", lpFiles, err)
	}

	// 2. Adopt loose single-file movie locally inside an online library via ResolveFolderLocally
	adopted, err := svc.ResolveFolderLocally(ctx, onlineMovieLib.ID, "Indie Film.mkv")
	if err != nil || adopted.Title != "Indie Film" || adopted.ExternalSource != "local_video" || !adopted.HasCover {
		t.Fatalf("ResolveFolderLocally failed: %+v err=%v", adopted, err)
	}
	movieFiles, err := mediaRepo.ListFilesByMediaID(ctx, adopted.ID)
	if err != nil || len(movieFiles) != 1 || movieFiles[0].RelativePath != "" || movieFiles[0].ThumbnailPath == "" {
		t.Fatalf("unexpected single movie files: %+v err=%v", movieFiles, err)
	}

	// 3. RefreshItem on locally adopted entry inside online library
	refreshed, err := svc.RefreshItem(ctx, adopted.ID)
	if err != nil || refreshed.Title != "Indie Film" {
		t.Fatalf("RefreshItem on locally adopted movie failed: %+v err=%v", refreshed, err)
	}
}

func TestHelperFFmpegScanner(t *testing.T) {
	if os.Getenv("GO_WANT_SCANNER_FFMPEG") != "1" {
		return
	}
	_, _ = os.Stdout.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xFF, 0xD9})
	os.Exit(0)
}

func TestServiceFFmpegFallbackCoverAndCachedThumbnails(t *testing.T) {
	tmp := t.TempDir()
	videoRoot := filepath.Join(tmp, "videos")
	showDir := filepath.Join(videoRoot, "RawStream")
	if err := os.MkdirAll(showDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ep1Path := filepath.Join(showDir, "Stream S01E01.mp4")
	ep2Path := filepath.Join(showDir, "Stream S01E02.mp4")
	if err := os.WriteFile(ep1Path, []byte("vid1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ep2Path, []byte("vid2"), 0o644); err != nil {
		t.Fatal(err)
	}

	fakeBin := filepath.Join(tmp, "ffmpeg-fake.exe")
	if err := os.WriteFile(fakeBin, []byte("exe"), 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(tmp, "media.db")
	sqlDB, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	mediaRepo := db.NewMediaRepository(sqlDB)
	libRepo := db.NewLibraryRepository(sqlDB)
	ctx := context.Background()

	lib, err := libRepo.Create(ctx, model.Library{
		Name:      "Videos",
		MediaType: model.MediaTypeVideo,
		Provider:  "local_video",
		RootPath:  videoRoot,
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{DBPath: dbPath, FFmpegPath: fakeBin}
	svc := NewService(provider.NewRegistry(provider.NewLocalVideoProvider()), mediaRepo, libRepo, func() config.Config { return cfg })
	svc.SetRequestDelay(0)
	svc.SetThumbGenerator(thumbgen.NewGeneratorWithFactory(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestHelperFFmpegScanner")
		cmd.Env = append(os.Environ(), "GO_WANT_SCANNER_FFMPEG=1")
		return cmd
	}))

	// Scan folder with NO cover.jpg -> auto-generates SQLite cover_blob via ffmpeg
	if err := svc.StartScan(lib.ID); err != nil {
		t.Fatal(err)
	}
	waitForPhase(t, svc, model.PhaseIdle)

	item, err := mediaRepo.GetByFolderName(ctx, lib.ID, "RawStream")
	if err != nil || !item.HasCover {
		t.Fatalf("expected auto-generated cover via ffmpeg: %+v err=%v", item, err)
	}

	// Generate cached episode thumbnails -> written into thumb_cache next to DB, NEVER into videoRoot
	genCount, err := svc.GenerateThumbnailsForItem(ctx, item.ID)
	if err != nil || genCount != 2 {
		t.Fatalf("GenerateThumbnailsForItem = (%d, %v), want (2, nil)", genCount, err)
	}
	entries, err := os.ReadDir(showDir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected source video dir untouched with only 2 files, got %d err=%v", len(entries), err)
	}

	// Re-scanning files preserves cached ThumbnailPath
	if _, err := svc.ScanFilesForItem(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	files, err := mediaRepo.ListFilesByMediaID(ctx, item.ID)
	if err != nil || len(files) != 2 || !files[0].HasThumbnail() || !files[1].HasThumbnail() {
		t.Fatalf("expected cached thumbnails preserved after ScanFilesForItem: %+v err=%v", files, err)
	}
}

func TestServiceLocalGameScanAndRefresh(t *testing.T) {
	tmp := t.TempDir()
	gameRoot := filepath.Join(tmp, "games")
	gameDir := filepath.Join(gameRoot, "Celeste")
	if err := os.MkdirAll(gameDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "Celeste.exe"), []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "cover.jpg"), []byte("cover"), 0o644); err != nil {
		t.Fatal(err)
	}

	sqlDB, err := db.Open(filepath.Join(tmp, "games.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	mediaRepo := db.NewMediaRepository(sqlDB)
	libRepo := db.NewLibraryRepository(sqlDB)
	ctx := context.Background()

	lib, err := libRepo.Create(ctx, model.Library{
		Name:      "Spiele",
		MediaType: model.MediaTypeGame,
		Provider:  "local_game",
		RootPath:  gameRoot,
	})
	if err != nil {
		t.Fatal(err)
	}

	svc := NewService(provider.NewRegistry(provider.NewLocalGameProvider()), mediaRepo, libRepo, nil)
	svc.SetRequestDelay(0)

	if err := svc.StartScan(lib.ID); err != nil {
		t.Fatal(err)
	}
	snap := waitForPhase(t, svc, model.PhaseIdle)
	if snap.AddedCount != 1 {
		t.Fatalf("expected 1 added game, got %+v", snap)
	}

	item, err := mediaRepo.GetByFolderName(ctx, lib.ID, "Celeste")
	if err != nil || !item.HasCover || item.GameOrigin() != model.GameOriginLocal {
		t.Fatalf("unexpected game item: %+v err=%v", item, err)
	}
	files, err := mediaRepo.ListFilesByMediaID(ctx, item.ID)
	if err != nil || len(files) != 1 || files[0].FileKind != "executable" {
		t.Fatalf("unexpected game files: %+v err=%v", files, err)
	}

	// Add installer and refresh locally
	if err := os.WriteFile(filepath.Join(gameDir, "setup_celeste.exe"), []byte("inst"), 0o644); err != nil {
		t.Fatal(err)
	}
	refreshed, err := svc.RefreshItem(ctx, item.ID)
	if err != nil || refreshed.UnitCount != 2 {
		t.Fatalf("RefreshItem failed: %+v err=%v", refreshed, err)
	}
}
