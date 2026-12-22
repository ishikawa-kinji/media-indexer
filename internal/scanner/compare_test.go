package scanner

import (
	"os"
	"path/filepath"
	"testing"

	"media-indexer/internal/model"
)

func TestCompareAllStatuses(t *testing.T) {
	rootDir := t.TempDir()
	for _, dir := range []string{"SyncedShow", "ChangedPathShow", "NewLocalShow"} {
		if err := os.MkdirAll(filepath.Join(rootDir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(rootDir, "readme.txt"), []byte("ignore"), 0o644); err != nil {
		t.Fatal(err)
	}

	lib := model.Library{ID: 1, Name: "Animes", MediaType: model.MediaTypeAnime, RootPath: rootDir}
	syncedAbs, _ := filepath.Abs(filepath.Join(rootDir, "SyncedShow"))
	dbItems := []model.MediaItem{
		{ID: 1, LibraryID: 1, FolderName: "SyncedShow", FolderPath: syncedAbs, Title: "Synced"},
		{ID: 2, LibraryID: 1, FolderName: "ChangedPathShow", FolderPath: `D:\OldDrive\ChangedPathShow`, Title: "Changed"},
		{ID: 3, LibraryID: 1, FolderName: "MissingLocalShow", FolderPath: filepath.Join(rootDir, "MissingLocalShow"), Title: "Missing"},
	}

	report := Compare(lib, dbItems, func(s string) string { return s }, func(q string) string { return "https://example.com/?q=" + q })
	if report.RootDirError != "" {
		t.Fatalf("unexpected RootDirError: %s", report.RootDirError)
	}
	if report.TotalDB != 3 || report.SyncedCount != 1 || report.NewLocalCount != 1 || report.PathChangedCount != 1 || report.MissingLocalCount != 1 {
		t.Fatalf("unexpected counts: %+v", report)
	}
	wantOrder := []model.SyncStatus{
		model.StatusNewLocal,
		model.StatusPathChanged,
		model.StatusMissingLocal,
		model.StatusSynced,
	}
	for i, want := range wantOrder {
		if report.Items[i].Status != want {
			t.Errorf("item[%d] status = %s, want %s", i, report.Items[i].Status, want)
		}
	}
}

func TestCompareUnreachableRootDir(t *testing.T) {
	missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
	lib := model.Library{ID: 1, Name: "Animes", RootPath: missingRoot}
	dbItems := []model.MediaItem{{ID: 1, LibraryID: 1, FolderName: "Frieren", Title: "Sousou no Frieren"}}

	report := Compare(lib, dbItems, nil, nil)
	if report.RootDirError == "" || report.MissingLocalCount != 0 || len(report.Items) != 1 || report.Items[0].Status != model.StatusUnknown {
		t.Fatalf("unexpected unreachable report: %+v", report)
	}
}

func TestCompareSingleFileMoviesOnlyInMovieLibrary(t *testing.T) {
	rootDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootDir, "MatrixFolder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "Inception (2010).mkv"), []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootDir, "Inception (2010)-thumb.jpg"), []byte("thumb"), 0o644); err != nil {
		t.Fatal(err)
	}

	movieLib := model.Library{ID: 1, Name: "Filme", MediaType: model.MediaTypeMovie, RootPath: rootDir}
	movieReport := Compare(movieLib, nil, nil, nil)
	if movieReport.NewLocalCount != 2 {
		t.Fatalf("expected 2 entries (folder + .mkv) for movie library, got %d: %+v", movieReport.NewLocalCount, movieReport.Items)
	}

	seriesLib := model.Library{ID: 2, Name: "Serien", MediaType: model.MediaTypeSeries, RootPath: rootDir}
	seriesReport := Compare(seriesLib, nil, nil, nil)
	if seriesReport.NewLocalCount != 1 || seriesReport.Items[0].FolderName != "MatrixFolder" {
		t.Fatalf("expected only folder for series library, got %+v", seriesReport.Items)
	}
}
