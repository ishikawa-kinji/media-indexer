package config

import (
	"os"
	"path/filepath"
	"testing"

	"anime-indexer/internal/model"
)

func TestLoadMissingFile(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "missing.json")
	cfg, exists, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("expected no error for missing file, got %v", err)
	}
	if exists {
		t.Fatalf("expected exists=false for missing file")
	}
	if cfg.IsConfigured() {
		t.Fatalf("expected empty config not to be configured")
	}
}

func TestSaveAndLoadRoundTripWithOverrides(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "sub", "config.json")
	dbPath := filepath.Join(tmpDir, "media_library.db")

	want := Config{
		DBPath:        "  " + dbPath + "  ",
		ListenAddr:    "127.0.0.1:9000",
		PublicBaseURL: "http://nas01:9000",
		FFmpegPath:    "  C:\\tools\\ffmpeg.exe ",
		Libraries: map[string]LibraryOverride{
			"Animes": {
				APIKey:         "secret-key",
				ClientRootPath: `\\nas01\Archiv\Animes`,
				CustomActions: []model.CustomAction{
					{Label: "Ordner", Scope: model.ActionScopeItem, Template: "trp://open?path={{folder_path_url}}"},
				},
			},
		},
	}
	if err := Save(cfgPath, want); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	got, exists, err := Load(cfgPath)
	if err != nil || !exists {
		t.Fatalf("Load failed: exists=%v err=%v", exists, err)
	}
	if got.DBPath != dbPath || got.ListenAddr != "127.0.0.1:9000" || got.PublicBaseURL != "http://nas01:9000" || got.FFmpegPath != `C:\tools\ffmpeg.exe` {
		t.Fatalf("unexpected loaded config: %+v", got)
	}
	if wantCache := filepath.Join(tmpDir, "thumb_cache"); got.ThumbCacheDir() != wantCache {
		t.Fatalf("ThumbCacheDir() = %q, want %q", got.ThumbCacheDir(), wantCache)
	}
	if !got.IsConfigured() {
		t.Fatalf("expected IsConfigured() == true")
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("expected Validate() == nil, got %v", err)
	}

	baseLib := model.Library{
		Name:           "animes",
		ClientRootPath: `D:\Fallback`,
	}
	eff, key := got.ApplyLibraryOverrides(baseLib)
	if key != "secret-key" || eff.ClientRootPath != `\\nas01\Archiv\Animes` || len(eff.CustomActions) != 1 {
		t.Fatalf("unexpected ApplyLibraryOverrides result: eff=%+v key=%q", eff, key)
	}
}

func TestLoadWithUTF8BOMAndInvalidJSON(t *testing.T) {
	tmp := t.TempDir()
	bomPath := filepath.Join(tmp, "bom.json")
	content := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"db_path":"media_library.db"}`)...)
	if err := os.WriteFile(bomPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, exists, err := Load(bomPath)
	if err != nil || !exists || cfg.DBPath != "media_library.db" {
		t.Fatalf("BOM load failed: cfg=%+v exists=%v err=%v", cfg, exists, err)
	}

	badPath := filepath.Join(tmp, "bad.json")
	if err := os.WriteFile(badPath, []byte("{invalid"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, exists, err = Load(badPath)
	if !exists || err == nil {
		t.Fatalf("expected exists=true and parse error for bad JSON")
	}
}

func TestValidateErrors(t *testing.T) {
	tmpDir := t.TempDir()
	existingDir := filepath.Join(tmpDir, "dir")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		cfg  Config
	}{
		{"empty db", Config{DBPath: ""}},
		{"db is dir", Config{DBPath: existingDir}},
		{"db parent missing", Config{DBPath: filepath.Join(tmpDir, "missing-sub", "test.db")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err == nil {
				t.Fatalf("expected Validate() error for %s", tc.name)
			}
		})
	}
}
