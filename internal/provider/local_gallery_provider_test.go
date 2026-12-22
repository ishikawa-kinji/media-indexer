package provider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"anime-indexer/internal/model"
)

func TestLocalGalleryProviderWithMetaJSON(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Sample Gallery [12345]")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	page1 := []byte("fake-png-page-1")
	coverBytes := []byte("fake-cover-jpg")
	if err := os.WriteFile(filepath.Join(dir, "01.png"), page1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "10.png"), []byte("page10"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2.png"), []byte("page2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cover.jpg"), coverBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	metaJSON := "\xef\xbb\xbf" + `{
		"id": 98765,
		"title": {
			"english": "English Gallery Title",
			"japanese": "日本語タイトル"
		},
		"num_pages": 12,
		"tags": [
			{"type": "artist", "name": "ExampleArtist"},
			{"type": "tag", "name": "Full Color"},
			{"type": "tag", "name": "full color"}
		]
	}`
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(metaJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	prov := NewLocalGalleryProvider()
	if prov.SupportsOnlineSearch() {
		t.Fatal("expected SupportsOnlineSearch() == false")
	}

	meta, err := prov.InspectLocalFolder(context.Background(), model.MediaTypeGallery, dir)
	if err != nil {
		t.Fatalf("InspectLocalFolder failed: %v", err)
	}
	if meta.ExternalID != "98765" || meta.ExternalSource != "local_gallery" {
		t.Fatalf("unexpected external info: %+v", meta)
	}
	if meta.TitleEnglish != "English Gallery Title" || meta.TitleNative != "日本語タイトル" {
		t.Fatalf("unexpected titles: %+v", meta)
	}
	if meta.UnitCount != 12 {
		t.Fatalf("expected UnitCount 12 from num_pages, got %d", meta.UnitCount)
	}
	if len(meta.MetaItems) != 2 {
		t.Fatalf("expected 2 deduplicated tags, got %+v", meta.MetaItems)
	}
	if string(meta.CoverBytes) != string(coverBytes) {
		t.Fatalf("expected preferred cover.jpg bytes, got %q", string(meta.CoverBytes))
	}
}

func TestLocalGalleryProviderFallbackWithoutMetaJSON(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Photo Album")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	page2 := []byte("second")
	page10 := []byte("tenth")
	if err := os.WriteFile(filepath.Join(dir, "page10.webp"), page10, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "page2.webp"), page2, 0o644); err != nil {
		t.Fatal(err)
	}

	prov := NewLocalGalleryProvider()
	meta, err := prov.InspectLocalFolder(context.Background(), model.MediaTypeGallery, dir)
	if err != nil {
		t.Fatalf("InspectLocalFolder failed: %v", err)
	}
	if meta.Title != "My Photo Album" || meta.UnitCount != 2 {
		t.Fatalf("unexpected fallback metadata: %+v", meta)
	}
	if string(meta.CoverBytes) != string(page2) {
		t.Fatalf("expected natural-first page2.webp as cover, got %q", string(meta.CoverBytes))
	}
}
