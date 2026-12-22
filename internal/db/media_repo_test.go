package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"media-indexer/internal/model"
)

func openTestRepos(t *testing.T) (*MediaRepository, *LibraryRepository, *sql.DB) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	rawDB, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() {
		_ = rawDB.Close()
	})
	return NewMediaRepository(rawDB), NewLibraryRepository(rawDB), rawDB
}

func TestLibraryAndMediaRepositoryCRUD(t *testing.T) {
	mediaRepo, libRepo, rawDB := openTestRepos(t)
	ctx := context.Background()

	lib1, err := libRepo.Create(ctx, model.Library{
		Name:           "Animes",
		MediaType:      model.MediaTypeAnime,
		Provider:       "anilist",
		RootPath:       `D:\Animes`,
		ClientRootPath: `\\nas01\Archiv\Animes`,
		CustomActions:  []model.CustomAction{{Label: "Open", Scope: model.ActionScopeItem, Template: "trp://open"}},
	})
	if err != nil {
		t.Fatalf("Create lib1 failed: %v", err)
	}
	lib2, err := libRepo.Create(ctx, model.Library{
		Name:      "Movies",
		MediaType: model.MediaTypeMovie,
		Provider:  "tmdb",
		RootPath:  `D:\Movies`,
	})
	if err != nil {
		t.Fatalf("Create lib2 failed: %v", err)
	}

	// Duplicate library name rejected case-insensitively
	if _, err := libRepo.Create(ctx, model.Library{Name: "animes", MediaType: model.MediaTypeAnime, Provider: "anilist", RootPath: `D:\Other`}); err == nil {
		t.Fatalf("expected duplicate library name error")
	}

	cover1 := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A}
	m1 := &model.MediaItem{
		LibraryID:      lib1.ID,
		MediaType:      model.MediaTypeAnime,
		FolderName:     "SharedFolderName",
		FolderPath:     `D:\Animes\SharedFolderName`,
		ExternalSource: "anilist",
		ExternalID:     "101",
		Title:          "Anime Title",
		Extra:          map[string]any{"mal_id": 201},
		MetaItems: []model.MetaItem{
			{Type: model.MetaTypeGenre, Name: "Adventure", Hidden: false},
			{Type: model.MetaTypeTag, Name: "Isekai", Hidden: false},
			{Type: model.MetaTypeTag, Name: "SpoilerTag", Hidden: true},
		},
	}
	if err := mediaRepo.Upsert(ctx, m1, cover1); err != nil {
		t.Fatalf("Upsert m1 failed: %v", err)
	}

	// Same folder name in a different library succeeds independently!
	m2 := &model.MediaItem{
		LibraryID:      lib2.ID,
		MediaType:      model.MediaTypeMovie,
		FolderName:     "SharedFolderName",
		FolderPath:     `D:\Movies\SharedFolderName`,
		ExternalSource: "tmdb",
		ExternalID:     "tt999",
		Title:          "Movie Title",
		MetaItems: []model.MetaItem{
			{Type: model.MetaTypeGenre, Name: "Adventure", Hidden: false},
		},
	}
	if err := mediaRepo.Upsert(ctx, m2, nil); err != nil {
		t.Fatalf("Upsert m2 in second library failed: %v", err)
	}

	list1, err := mediaRepo.ListByLibrary(ctx, lib1.ID)
	if err != nil || len(list1) != 1 {
		t.Fatalf("ListByLibrary lib1 = %d err=%v", len(list1), err)
	}
	if list1[0].MALID() != 201 || !list1[0].HasCover || len(list1[0].VisibleMetaItems()) != 2 || len(list1[0].HiddenMetaItems()) != 1 {
		t.Fatalf("unexpected m1 loaded: %+v", list1[0])
	}

	// Cover blob preserved on Upsert with nil cover
	m1.Title = "Anime Title Updated"
	if err := mediaRepo.Upsert(ctx, m1, nil); err != nil {
		t.Fatal(err)
	}
	gotBlob, err := mediaRepo.GetCoverBlob(ctx, list1[0].ID)
	if err != nil || !bytes.Equal(gotBlob, cover1) {
		t.Fatalf("expected preserved cover blob, err=%v", err)
	}

	// ListVisibleMetaItemCounts scoped by library vs all
	countsLib1, err := mediaRepo.ListVisibleMetaItemCounts(ctx, lib1.ID)
	if err != nil || len(countsLib1) != 2 {
		t.Fatalf("expected 2 visible meta counts in lib1, got %+v err=%v", countsLib1, err)
	}
	countsAll, err := mediaRepo.ListVisibleMetaItemCounts(ctx, 0)
	if err != nil || countsAll[0].Name != "Adventure" || countsAll[0].Count != 2 {
		t.Fatalf("expected Adventure count 2 across all libs, got %+v err=%v", countsAll, err)
	}

	// MediaFiles CRUD (with SeasonNumber & ThumbnailPath ordering)
	if err := mediaRepo.ReplaceFiles(ctx, list1[0].ID, []model.MediaFile{
		{FileKind: "video", FileName: "OVA.mkv", RelativePath: "Specials/OVA.mkv", FilePath: `D:\Animes\SharedFolderName\Specials\OVA.mkv`, SeasonNumber: 0, SortIndex: 0},
		{FileKind: "video", FileName: "S02E01.mkv", RelativePath: "S02E01.mkv", FilePath: `D:\Animes\SharedFolderName\S02E01.mkv`, SeasonNumber: 2, SortIndex: 1, ThumbnailPath: `D:\Animes\SharedFolderName\S02E01-thumb.jpg`},
		{FileKind: "video", FileName: "S01E02.mkv", RelativePath: "S01E02.mkv", FilePath: `D:\Animes\SharedFolderName\S01E02.mkv`, SeasonNumber: 1, SortIndex: 2},
		{FileKind: "video", FileName: "S01E01.mkv", RelativePath: "S01E01.mkv", FilePath: `D:\Animes\SharedFolderName\S01E01.mkv`, SeasonNumber: 1, SortIndex: 1, ThumbnailPath: `D:\Animes\SharedFolderName\S01E01-thumb.jpg`},
	}); err != nil {
		t.Fatal(err)
	}
	files, err := mediaRepo.ListFilesByMediaID(ctx, list1[0].ID)
	if err != nil || len(files) != 4 || files[0].FileName != "S01E01.mkv" || files[1].FileName != "S01E02.mkv" || files[2].FileName != "S02E01.mkv" || files[3].FileName != "OVA.mkv" {
		t.Fatalf("unexpected media files ordering: %+v err=%v", files, err)
	}
	if files[0].ThumbnailPath != `D:\Animes\SharedFolderName\S01E01-thumb.jpg` || files[0].SeasonNumber != 1 {
		t.Fatalf("unexpected season/thumbnail on first file: %+v", files[0])
	}
	gotFile, err := mediaRepo.GetFileByID(ctx, list1[0].ID, files[0].ID)
	if err != nil || gotFile.FileName != files[0].FileName || gotFile.ThumbnailPath != files[0].ThumbnailPath {
		t.Fatalf("GetFileByID failed: %+v err=%v", gotFile, err)
	}
	if _, err := mediaRepo.GetFileByID(ctx, list1[0].ID+999, files[0].ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows on cross-item GetFileByID, got %v", err)
	}

	// UpdateCoverBlob and UpdateFileThumbnailPath
	newCover := []byte("generated-jpeg-cover")
	if err := mediaRepo.UpdateCoverBlob(ctx, list1[0].ID, newCover); err != nil {
		t.Fatalf("UpdateCoverBlob failed: %v", err)
	}
	gotNewCover, err := mediaRepo.GetCoverBlob(ctx, list1[0].ID)
	if err != nil || !bytes.Equal(gotNewCover, newCover) {
		t.Fatalf("expected updated cover blob, got %q err=%v", string(gotNewCover), err)
	}
	if err := mediaRepo.UpdateFileThumbnailPath(ctx, list1[0].ID, files[2].ID, `C:\cache\ep.jpg`); err != nil {
		t.Fatalf("UpdateFileThumbnailPath failed: %v", err)
	}
	gotUpdatedFile, err := mediaRepo.GetFileByID(ctx, list1[0].ID, files[2].ID)
	if err != nil || gotUpdatedFile.ThumbnailPath != `C:\cache\ep.jpg` {
		t.Fatalf("expected updated thumbnail_path, got %+v err=%v", gotUpdatedFile, err)
	}

	// Deleting lib1 cascades to media_items, media_meta_items, and media_files
	if err := libRepo.DeleteByID(ctx, lib1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := mediaRepo.GetByID(ctx, list1[0].ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected m1 deleted via cascade, got %v", err)
	}
	var remainingFiles int
	if err := rawDB.QueryRow(`SELECT COUNT(*) FROM media_files`).Scan(&remainingFiles); err != nil || remainingFiles != 0 {
		t.Fatalf("expected 0 remaining media_files after cascade, got %d err=%v", remainingFiles, err)
	}
}

func TestOpenMigratesLegacyMediaFilesColumns(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacyDB.Exec(`
		CREATE TABLE libraries (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE, media_type TEXT NOT NULL, provider TEXT NOT NULL, root_path TEXT NOT NULL);
		CREATE TABLE media_items (id INTEGER PRIMARY KEY AUTOINCREMENT, library_id INTEGER NOT NULL, media_type TEXT NOT NULL, folder_name TEXT NOT NULL, UNIQUE(library_id, folder_name));
		CREATE TABLE media_files (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			media_item_id INTEGER NOT NULL,
			file_kind TEXT NOT NULL DEFAULT 'video',
			file_name TEXT NOT NULL,
			relative_path TEXT NOT NULL,
			file_path TEXT NOT NULL,
			sort_index INTEGER NOT NULL DEFAULT 0,
			file_size INTEGER NOT NULL DEFAULT 0,
			last_seen TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
	`)
	_ = legacyDB.Close()
	if err != nil {
		t.Fatal(err)
	}

	migratedDB, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open migration failed: %v", err)
	}
	defer migratedDB.Close()

	rows, err := migratedDB.Query(`PRAGMA table_info(media_files);`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		found[name] = true
	}
	if !found["season_number"] || !found["thumbnail_path"] {
		t.Fatalf("expected migrated columns season_number and thumbnail_path, got %+v", found)
	}
}
