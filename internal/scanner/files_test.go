package scanner

import (
	"os"
	"path/filepath"
	"testing"

	"anime-indexer/internal/model"
)

func TestParseSortIndexAndScanFolderMediaFiles(t *testing.T) {
	if got := ParseSortIndex("[SubsPlease] Frieren - 12 (1080p).mkv", model.MediaTypeAnime); got != 12 {
		t.Fatalf("ParseSortIndex anime = %d, want 12", got)
	}
	if got := ParseSortIndex("page_007.png", model.MediaTypeGallery); got != 7 {
		t.Fatalf("ParseSortIndex gallery = %d, want 7", got)
	}

	tmp := t.TempDir()
	showDir := filepath.Join(tmp, "Show")
	if err := os.MkdirAll(filepath.Join(showDir, "Specials"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"Show - 02.mkv", "Show - 01.mkv", "Specials/OVA.mp4", "cover.jpg", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(showDir, rel), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	vids, err := ScanFolderMediaFiles(model.MediaTypeAnime, showDir)
	if err != nil || len(vids) != 3 {
		t.Fatalf("expected 3 videos, got %d err=%v", len(vids), err)
	}
	if vids[0].SortIndex != 1 || vids[1].SortIndex != 2 || vids[2].SortIndex != 0 {
		t.Fatalf("unexpected video sort order: %+v", vids)
	}

	imgs, err := ScanFolderMediaFiles(model.MediaTypeGallery, showDir)
	if err != nil || len(imgs) != 1 || imgs[0].FileKind != "image" {
		t.Fatalf("expected 1 image for gallery scan, got %+v err=%v", imgs, err)
	}
}

func TestParseSeasonEpisodeThumbnailsAndSingleMovieFile(t *testing.T) {
	s, e := ParseSeasonEpisode("Gronkh - Skyrim S01E001.mp4", model.MediaTypeVideo)
	if s != 1 || e != 1 {
		t.Fatalf("ParseSeasonEpisode(S01E001) = (%d, %d), want (1, 1)", s, e)
	}
	s, e = ParseSeasonEpisode("Show.2x12.mkv", model.MediaTypeSeries)
	if s != 2 || e != 12 {
		t.Fatalf("ParseSeasonEpisode(2x12) = (%d, %d), want (2, 12)", s, e)
	}

	tmp := t.TempDir()
	seriesDir := filepath.Join(tmp, "Gronkh - Skyrim")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		"Gronkh - Skyrim S02E001.mp4",
		"Gronkh - Skyrim S01E002.mp4",
		"Gronkh - Skyrim S01E001.mp4",
		"Gronkh - Skyrim S01E001-thumb.jpg",
		"Gronkh - Skyrim S01E002.png",
		"cover.jpg",
	} {
		if err := os.WriteFile(filepath.Join(seriesDir, f), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	files, err := ScanFolderMediaFiles(model.MediaTypeVideo, seriesDir)
	if err != nil || len(files) != 3 {
		t.Fatalf("expected 3 videos, got %d err=%v", len(files), err)
	}
	if files[0].FileName != "Gronkh - Skyrim S01E001.mp4" || files[1].FileName != "Gronkh - Skyrim S01E002.mp4" || files[2].FileName != "Gronkh - Skyrim S02E001.mp4" {
		t.Fatalf("unexpected season/episode order: %+v", files)
	}
	if filepath.Base(files[0].ThumbnailPath) != "Gronkh - Skyrim S01E001-thumb.jpg" {
		t.Fatalf("expected S01E001-thumb.jpg, got %q", files[0].ThumbnailPath)
	}
	if filepath.Base(files[1].ThumbnailPath) != "Gronkh - Skyrim S01E002.png" {
		t.Fatalf("expected fallback S01E002.png, got %q", files[1].ThumbnailPath)
	}
	if files[2].ThumbnailPath != "" {
		t.Fatalf("expected no thumbnail for S02E001, got %q", files[2].ThumbnailPath)
	}

	// Single-file movie scan
	moviePath := filepath.Join(tmp, "Inception (2010).mkv")
	if err := os.WriteFile(moviePath, []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "Inception (2010)-thumb.jpg"), []byte("thumb"), 0o644); err != nil {
		t.Fatal(err)
	}
	movieFiles, err := ScanFolderMediaFiles(model.MediaTypeMovie, moviePath)
	if err != nil || len(movieFiles) != 1 || movieFiles[0].RelativePath != "" || movieFiles[0].SortIndex != 1 {
		t.Fatalf("unexpected single movie files: %+v err=%v", movieFiles, err)
	}
	if filepath.Base(movieFiles[0].ThumbnailPath) != "Inception (2010)-thumb.jpg" {
		t.Fatalf("expected movie thumbnail, got %q", movieFiles[0].ThumbnailPath)
	}
}

func TestScanFolderMediaFilesGameClassificationAndSorting(t *testing.T) {
	tmp := t.TempDir()
	gameDir := filepath.Join(tmp, "Hades")
	if err := os.MkdirAll(filepath.Join(gameDir, "x64"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		"unins000.exe",
		"patch.7z",
		"setup_hades.exe",
		"disc1.iso",
		"Hades.exe",
		"cover.png",
		"readme.txt",
	} {
		if err := os.WriteFile(filepath.Join(gameDir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	files, err := ScanFolderMediaFiles(model.MediaTypeGame, gameDir)
	if err != nil || len(files) != 5 {
		t.Fatalf("expected 5 classified game files, got %d err=%v", len(files), err)
	}
	if files[0].FileName != "Hades.exe" || files[0].FileKind != "executable" {
		t.Fatalf("expected Hades.exe first, got %+v", files[0])
	}
	if files[1].FileKind != "installer" || files[2].FileKind != "installer" {
		t.Fatalf("expected installers next, got %+v", files[1:3])
	}
	if files[3].FileName != "patch.7z" || files[3].FileKind != "archive" {
		t.Fatalf("expected archive 4th, got %+v", files[3])
	}
	if files[4].FileName != "unins000.exe" || files[4].FileKind != "executable" {
		t.Fatalf("expected noisy unins000.exe last, got %+v", files[4])
	}
}
