package provider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"media-indexer/internal/model"
)

type stubStoreProvider struct{}

func (s *stubStoreProvider) ID() string          { return "steam_stub" }
func (s *stubStoreProvider) DisplayName() string { return "Steam (Stub)" }
func (s *stubStoreProvider) RequiresCredentials() bool {
	return true
}
func (s *stubStoreProvider) FetchOwnedGames(_ context.Context, _ map[string]string) ([]StoreGameEntry, error) {
	return nil, nil
}
func (s *stubStoreProvider) BuildInstallURI(id string) string { return "steam://install/" + id }
func (s *stubStoreProvider) BuildLaunchURI(id string) string  { return "steam://run/" + id }
func (s *stubStoreProvider) SupportsClientInstallDetection() bool {
	return true
}

func TestGameStoreRegistrySymbolicContract(t *testing.T) {
	var ifaceCheck GameStoreProvider = &stubStoreProvider{}
	reg := NewGameStoreRegistry(ifaceCheck)
	got, ok := reg.Get("steam_stub")
	if !ok || got.BuildLaunchURI("367520") != "steam://run/367520" {
		t.Fatalf("GameStoreRegistry lookup failed: %v", ok)
	}
	if len(reg.List()) != 1 {
		t.Fatalf("expected 1 registered symbolic store")
	}
}

func TestLocalGameProviderInspectFolderAndCoverPriority(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Hades")
	if err := os.MkdirAll(filepath.Join(dir, "Screens"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "Screens", "shot1.png"), []byte("shot"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "boxart.png"), []byte("boxart-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "setup_hades.exe"), []byte("setup"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Hades.exe"), []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "patch.7z"), []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{
		"title": {"english": "Hades"},
		"description": "Rogue-like dungeon crawler.",
		"platform": "PC / Windows",
		"developer": "Supergiant Games",
		"tags": [{"type": "genre", "name": "Action"}]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	prov := NewLocalGameProvider()
	if prov.SupportsOnlineSearch() {
		t.Fatal("expected SupportsOnlineSearch() == false")
	}

	meta, err := prov.InspectLocalFolder(context.Background(), model.MediaTypeGame, dir)
	if err != nil {
		t.Fatalf("InspectLocalFolder failed: %v", err)
	}
	if meta.Title != "Hades" || meta.Description != "Rogue-like dungeon crawler." || meta.UnitCount != 3 {
		t.Fatalf("unexpected game metadata: %+v", meta)
	}
	if string(meta.CoverBytes) != "boxart-bytes" {
		t.Fatalf("expected boxart.png cover bytes, got %q", string(meta.CoverBytes))
	}
	if meta.Extra["game_origin"] != "local" || meta.Extra["platform"] != "PC / Windows" || meta.Extra["detected_executable"] != "Hades.exe" {
		t.Fatalf("unexpected game Extra map: %+v", meta.Extra)
	}
}
