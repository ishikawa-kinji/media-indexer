package provider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"media-indexer/internal/model"
)

func TestLocalVideoProviderFolderCoverPriorityAndEpisodeThumbs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Gronkh - Skyrim")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	epThumb := []byte("episode-thumb-bytes")
	mainCover := []byte("series-cover-bytes")
	if err := os.WriteFile(filepath.Join(dir, "Gronkh - Skyrim S01E001.mp4"), []byte("video1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Gronkh - Skyrim S01E001-thumb.jpg"), epThumb, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cover.jpg"), mainCover, 0o644); err != nil {
		t.Fatal(err)
	}

	prov := NewLocalVideoProvider()
	if prov.SupportsOnlineSearch() {
		t.Fatal("expected SupportsOnlineSearch() == false")
	}

	meta, err := prov.InspectLocalFolder(context.Background(), model.MediaTypeVideo, dir)
	if err != nil {
		t.Fatalf("InspectLocalFolder failed: %v", err)
	}
	if meta.Title != "Gronkh - Skyrim" || meta.UnitCount != 1 {
		t.Fatalf("unexpected folder metadata: %+v", meta)
	}
	if string(meta.CoverBytes) != string(mainCover) {
		t.Fatalf("expected cover.jpg bytes, got %q", string(meta.CoverBytes))
	}
}

func TestLocalVideoProviderNonThumbFallbackAndSingleFileMovie(t *testing.T) {
	root := t.TempDir()

	// Folder with custom-named top-level poster image + episode thumb + meta.json
	seriesDir := filepath.Join(root, "Lets Play")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seriesDir, "Ep S01E01.mp4"), []byte("vid"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seriesDir, "Ep S01E01-thumb.jpg"), []byte("thumb1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seriesDir, "artwork.png"), []byte("main-artwork"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seriesDir, "meta.json"), []byte(`{"title":{"english":"Custom LP Title"},"tags":[{"type":"tag","name":"RPG"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	prov := NewLocalVideoProvider()
	meta, err := prov.InspectLocalFolder(context.Background(), model.MediaTypeVideo, seriesDir)
	if err != nil {
		t.Fatalf("InspectLocalFolder series failed: %v", err)
	}
	if meta.Title != "Custom LP Title" || len(meta.MetaItems) != 1 || string(meta.CoverBytes) != "main-artwork" {
		t.Fatalf("unexpected metadata with meta.json & artwork: %+v", meta)
	}

	// Single-file movie + matching thumbnail
	movieFile := filepath.Join(root, "Inception (2010).mkv")
	if err := os.WriteFile(movieFile, []byte("movie-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Inception (2010)-thumb.jpg"), []byte("movie-thumb"), 0o644); err != nil {
		t.Fatal(err)
	}
	movieMeta, err := prov.InspectLocalFolder(context.Background(), model.MediaTypeMovie, movieFile)
	if err != nil {
		t.Fatalf("InspectLocalFolder single movie failed: %v", err)
	}
	if movieMeta.Title != "Inception (2010)" || movieMeta.UnitCount != 1 || string(movieMeta.CoverBytes) != "movie-thumb" {
		t.Fatalf("unexpected single movie metadata: %+v", movieMeta)
	}
}
