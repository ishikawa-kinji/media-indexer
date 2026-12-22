package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"media-indexer/internal/model"
)

const (
	// DefaultConfigPath is the default configuration file name in the working directory.
	DefaultConfigPath = "config.json"
	// DefaultDBPath is the default SQLite database file name for the multi-library hub.
	DefaultDBPath = "media_library.db"
	// DefaultListenAddr is the default HTTP bind address for the web interface.
	DefaultListenAddr = "127.0.0.1:8765"
)

// LibraryOverride provides optional per-library settings and API keys in config.json keyed by library name.
type LibraryOverride struct {
	APIKey              string               `json:"api_key,omitempty"`
	ClientRootPath      string               `json:"client_root_path,omitempty"`
	ClientPathSeparator string               `json:"client_path_separator,omitempty"`
	CustomActions       []model.CustomAction `json:"custom_actions,omitempty"`
}

// Config holds global application settings and optional per-library overrides/API keys.
type Config struct {
	DBPath        string                     `json:"db_path"`
	ListenAddr    string                     `json:"listen_addr,omitempty"`
	PublicBaseURL string                     `json:"public_base_url,omitempty"`
	FFmpegPath    string                     `json:"ffmpeg_path,omitempty"`
	Libraries     map[string]LibraryOverride `json:"libraries,omitempty"`
}

// ThumbCacheDir returns the local thumbnail cache directory alongside the SQLite database file.
func (c Config) ThumbCacheDir() string {
	dbPath := strings.TrimSpace(c.DBPath)
	if dbPath == "" {
		dbPath = DefaultDBPath
	}
	dir := filepath.Dir(dbPath)
	if dir == "" || dir == "." {
		return "thumb_cache"
	}
	return filepath.Join(dir, "thumb_cache")
}

// EffectiveListenAddr returns ListenAddr or DefaultListenAddr if unset.
func (c Config) EffectiveListenAddr() string {
	addr := strings.TrimSpace(c.ListenAddr)
	if addr == "" {
		return DefaultListenAddr
	}
	return addr
}

// IsConfigured reports whether DBPath is set.
func (c Config) IsConfigured() bool {
	return strings.TrimSpace(c.DBPath) != ""
}

// Validate checks that DBPath points to a valid file location.
func (c Config) Validate() error {
	dbPath := strings.TrimSpace(c.DBPath)
	if dbPath == "" {
		return errors.New("Datenbankpfad (DBPath) darf nicht leer sein")
	}
	if dbInfo, err := os.Stat(dbPath); err == nil && dbInfo.IsDir() {
		return fmt.Errorf("Datenbankpfad '%s' ist ein Verzeichnis, keine Datei", dbPath)
	}

	parentDir := filepath.Dir(dbPath)
	if parentDir != "" && parentDir != "." {
		parentInfo, err := os.Stat(parentDir)
		if err != nil {
			return fmt.Errorf("Zielordner der Datenbank '%s' existiert nicht: %w", parentDir, err)
		}
		if !parentInfo.IsDir() {
			return fmt.Errorf("Zielpfad '%s' für die Datenbank ist kein Verzeichnis", parentDir)
		}
	}
	return nil
}

// LibraryOverrideFor looks up per-library overrides by library name (case-insensitive).
func (c Config) LibraryOverrideFor(name string) (LibraryOverride, bool) {
	if len(c.Libraries) == 0 {
		return LibraryOverride{}, false
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return LibraryOverride{}, false
	}
	if ov, ok := c.Libraries[trimmed]; ok {
		return ov, true
	}
	for k, ov := range c.Libraries {
		if strings.EqualFold(strings.TrimSpace(k), trimmed) {
			return ov, true
		}
	}
	return LibraryOverride{}, false
}

// ApplyLibraryOverrides overlays any non-empty config.json overrides for lib.Name onto a copy of lib
// and returns the effective Library together with any configured APIKey.
func (c Config) ApplyLibraryOverrides(lib model.Library) (model.Library, string) {
	ov, ok := c.LibraryOverrideFor(lib.Name)
	if !ok {
		return lib, ""
	}
	if strings.TrimSpace(ov.ClientRootPath) != "" {
		lib.ClientRootPath = strings.TrimSpace(ov.ClientRootPath)
	}
	if strings.TrimSpace(ov.ClientPathSeparator) != "" {
		lib.ClientPathSeparator = strings.TrimSpace(ov.ClientPathSeparator)
	}
	if len(ov.CustomActions) > 0 {
		copied := make([]model.CustomAction, len(ov.CustomActions))
		copy(copied, ov.CustomActions)
		lib.CustomActions = copied
	}
	return lib, strings.TrimSpace(ov.APIKey)
}

// Load reads configuration from path. If the file does not exist, it returns (Config{}, false, nil).
func Load(path string) (Config, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, false, nil
		}
		return Config{}, false, fmt.Errorf("Konfiguration '%s' konnte nicht gelesen werden: %w", path, err)
	}

	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, true, fmt.Errorf("Konfiguration '%s' ist ungültiges JSON: %w", path, err)
	}
	cfg.DBPath = strings.TrimSpace(cfg.DBPath)
	cfg.ListenAddr = strings.TrimSpace(cfg.ListenAddr)
	cfg.PublicBaseURL = strings.TrimSpace(cfg.PublicBaseURL)
	cfg.FFmpegPath = strings.TrimSpace(cfg.FFmpegPath)
	return cfg, true, nil
}

// Save writes cfg atomically as formatted JSON to path.
func Save(path string, cfg Config) error {
	cfg.DBPath = strings.TrimSpace(cfg.DBPath)
	cfg.ListenAddr = strings.TrimSpace(cfg.ListenAddr)
	cfg.PublicBaseURL = strings.TrimSpace(cfg.PublicBaseURL)
	cfg.FFmpegPath = strings.TrimSpace(cfg.FFmpegPath)

	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("Konfigurationsverzeichnis konnte nicht erstellt werden: %w", err)
		}
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("Konfiguration konnte nicht serialisiert werden: %w", err)
	}
	data = append(data, '\n')

	tmpFile, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("temporäre Konfigurationsdatei konnte nicht erstellt werden: %w", err)
	}
	tmpPath := tmpFile.Name()

	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("Konfiguration konnte nicht geschrieben werden: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("Konfigurationsdatei konnte nicht geschlossen werden: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("Konfiguration konnte nicht gespeichert werden: %w", err)
	}
	cleanup = false
	return nil
}
