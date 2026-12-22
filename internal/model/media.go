package model

import (
	"fmt"
	"strings"
)

// MediaType identifies the kind of media managed by a library.
type MediaType string

const (
	MediaTypeAnime   MediaType = "anime"
	MediaTypeSeries  MediaType = "series"
	MediaTypeMovie   MediaType = "movie"
	MediaTypeVideo   MediaType = "video"
	MediaTypeGame    MediaType = "game"
	MediaTypeGallery MediaType = "gallery"
)

// ValidMediaType reports whether s is a supported MediaType.
func ValidMediaType(s string) bool {
	switch MediaType(s) {
	case MediaTypeAnime, MediaTypeSeries, MediaTypeMovie, MediaTypeVideo, MediaTypeGame, MediaTypeGallery:
		return true
	default:
		return false
	}
}

// MediaTypeLabel returns a German display label for t.
func MediaTypeLabel(t MediaType) string {
	switch t {
	case MediaTypeAnime:
		return "Anime"
	case MediaTypeSeries:
		return "Serien"
	case MediaTypeMovie:
		return "Filme"
	case MediaTypeVideo:
		return "Videos"
	case MediaTypeGame:
		return "Spiele"
	case MediaTypeGallery:
		return "Bildergalerien"
	default:
		return string(t)
	}
}

const (
	ActionScopeItem        = "item"
	ActionScopeFile        = "file"
	ActionScopeGameInstall = "game_install"
	ActionScopeGameLaunch  = "game_launch"
)

// NormalizeActionScope converts legacy ("anime"/"episode") or new scopes to canonical constants.
func NormalizeActionScope(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case ActionScopeItem, "anime":
		return ActionScopeItem, true
	case ActionScopeFile, "episode":
		return ActionScopeFile, true
	case ActionScopeGameInstall:
		return ActionScopeGameInstall, true
	case ActionScopeGameLaunch:
		return ActionScopeGameLaunch, true
	default:
		return "", false
	}
}

// GameOrigin identifies whether a game comes from local storage or an online game store.
type GameOrigin string

const (
	GameOriginLocal GameOrigin = "local"
	GameOriginStore GameOrigin = "store"
)

// GameInstallState identifies whether a game is installed on a specific client device.
type GameInstallState string

const (
	GameNotInstalled GameInstallState = "not_installed"
	GameInstalled    GameInstallState = "installed"
)

// DefaultClientDeviceID is the default client device identifier when none is selected.
const DefaultClientDeviceID = "default"

// NormalizeGameInstallState normalizes a game installation state string.
func NormalizeGameInstallState(s string) (GameInstallState, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(GameNotInstalled):
		return GameNotInstalled, true
	case string(GameInstalled):
		return GameInstalled, true
	default:
		return "", false
	}
}

// ClientGameState stores the per-user, per-client-device installation and launch info for a game.
type ClientGameState struct {
	UserID       int64            `json:"user_id"`
	DeviceID     string           `json:"device_id"`
	MediaItemID  int64            `json:"media_item_id"`
	InstallState GameInstallState `json:"install_state"`
	InstallPath  string           `json:"install_path"`
	LaunchPath   string           `json:"launch_path"`
	UpdatedAt    string           `json:"updated_at"`
}

// IsInstalled reports whether the game is marked as installed on the client device.
func (c ClientGameState) IsInstalled() bool {
	return c.InstallState == GameInstalled
}

// CustomAction defines a configurable custom URL action (e.g. trp://...) for an item or file.
type CustomAction struct {
	Label    string `json:"label"`
	Scope    string `json:"scope"`
	Template string `json:"template"`
}

// Library represents a configured media collection stored in SQLite.
type Library struct {
	ID                  int64
	Name                string
	MediaType           MediaType
	Provider            string
	RootPath            string
	ClientRootPath      string
	ClientPathSeparator string
	CustomActions       []CustomAction
	CreatedAt           string
}

// EffectiveClientSeparator returns the path separator used when mapping paths for clients.
func (l Library) EffectiveClientSeparator() string {
	sep := strings.TrimSpace(l.ClientPathSeparator)
	if sep == "/" || sep == `\` {
		return sep
	}
	if strings.Contains(l.ClientRootPath, `\`) {
		return `\`
	}
	return "/"
}

// MapFolderPath maps a folder name to the client-visible path using ClientRootPath if set,
// otherwise falling back to fallbackServerPath.
func (l Library) MapFolderPath(folderName, fallbackServerPath string) string {
	clientRoot := strings.TrimSpace(l.ClientRootPath)
	if clientRoot == "" {
		return fallbackServerPath
	}
	sep := l.EffectiveClientSeparator()
	trimmedRoot := trimTrailingPathSeps(clientRoot)
	return trimmedRoot + sep + strings.TrimLeft(folderName, `/\`)
}

// MapFilePath maps a folder and relative file path to the client-visible path using ClientRootPath if set,
// otherwise falling back to fallbackServerPath.
func (l Library) MapFilePath(folderName, relativePath, fallbackServerPath string) string {
	clientRoot := strings.TrimSpace(l.ClientRootPath)
	if clientRoot == "" {
		return fallbackServerPath
	}
	sep := l.EffectiveClientSeparator()
	baseFolder := l.MapFolderPath(folderName, "")
	normRel := strings.ReplaceAll(relativePath, `/`, sep)
	normRel = strings.ReplaceAll(normRel, `\`, sep)
	normRel = strings.TrimLeft(normRel, `/\`)
	if normRel == "" {
		return baseFolder
	}
	return baseFolder + sep + normRel
}

func trimTrailingPathSeps(p string) string {
	if p == "/" || p == `\` || p == `\\` {
		return p
	}
	return strings.TrimRight(p, `/\`)
}

// SyncStatus describes the synchronization state between a local folder and the SQLite database.
type SyncStatus string

const (
	StatusSynced       SyncStatus = "synced"
	StatusNewLocal     SyncStatus = "new_local"
	StatusPathChanged  SyncStatus = "path_changed"
	StatusMissingLocal SyncStatus = "missing_local"
	StatusUnknown      SyncStatus = "unknown"
)

// ScanPhase represents the current lifecycle phase of the repeatable scan service.
type ScanPhase string

const (
	PhaseIdle       ScanPhase = "idle"
	PhaseScanning   ScanPhase = "scanning"
	PhaseSelecting  ScanPhase = "selecting"
	PhaseUnmatched  ScanPhase = "unmatched"
	PhaseProcessing ScanPhase = "processing"
)

const (
	MetaTypeGenre = "genre"
	MetaTypeTag   = "tag"
)

// MetaItem represents a genre, tag, or similar attribute associated with a media item.
type MetaItem struct {
	ID     int64  `json:"-"`
	Type   string `json:"type"`
	Name   string `json:"name"`
	Hidden bool   `json:"hidden,omitempty"`
}

// MetaItemCount represents a visible meta item and how many media items carry it.
type MetaItemCount struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// AniListTag represents a tag returned by the AniList GraphQL API.
type AniListTag struct {
	Name             string `json:"name"`
	IsMediaSpoiler   bool   `json:"isMediaSpoiler"`
	IsGeneralSpoiler bool   `json:"isGeneralSpoiler"`
}

// AniListMedia represents an anime entry returned by the AniList GraphQL API.
type AniListMedia struct {
	ID           int    `json:"id"`
	IDMal        int    `json:"idMal"`
	SiteURL      string `json:"siteUrl"`
	Format       string `json:"format"`
	Description  string `json:"description"`
	Episodes     int    `json:"episodes"`
	AverageScore int    `json:"averageScore"`
	SeasonYear   int    `json:"seasonYear"`
	Status       string `json:"status"`
	Title        struct {
		Romaji  string `json:"romaji"`
		English string `json:"english"`
		Native  string `json:"native"`
	} `json:"title"`
	CoverImage struct {
		ExtraLarge string `json:"extraLarge"`
		Large      string `json:"large"`
	} `json:"coverImage"`
	Genres []string     `json:"genres"`
	Tags   []AniListTag `json:"tags"`
}

// MediaItem represents a single indexed media item (anime, movie, series, game, gallery) in SQLite.
type MediaItem struct {
	ID             int64
	LibraryID      int64
	MediaType      MediaType
	FolderName     string
	FolderPath     string
	ExternalSource string
	ExternalID     string
	ExternalURL    string
	Title          string
	TitleEnglish   string
	TitleNative    string
	Description    string
	UnitCount      int
	Score          float64
	Year           int
	Status         string
	Extra          map[string]any
	CoverURL       string
	HasCover       bool
	LastUpdated    string
	MetaItems      []MetaItem
	UserState      *UserMediaState
}

// DisplayTitle returns the preferred display title: English -> Title -> FolderName.
func (m MediaItem) DisplayTitle() string {
	if t := strings.TrimSpace(m.TitleEnglish); t != "" {
		return t
	}
	if t := strings.TrimSpace(m.Title); t != "" {
		return t
	}
	return m.FolderName
}

// MALID extracts an integer MyAnimeList ID from Extra if present.
func (m MediaItem) MALID() int {
	if m.Extra == nil {
		return 0
	}
	switch v := m.Extra["mal_id"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

// VisibleMetaItems returns all non-hidden genres and tags assigned to the item.
func (m MediaItem) VisibleMetaItems() []MetaItem {
	var out []MetaItem
	for _, item := range m.MetaItems {
		if !item.Hidden {
			out = append(out, item)
		}
	}
	return out
}

// HiddenMetaItems returns all spoiler/hidden tags assigned to the item.
func (m MediaItem) HiddenMetaItems() []MetaItem {
	var out []MetaItem
	for _, item := range m.MetaItems {
		if item.Hidden {
			out = append(out, item)
		}
	}
	return out
}

// VisibleMetaNames returns the names of all non-hidden genres and tags assigned to the item.
func (m MediaItem) VisibleMetaNames() []string {
	out := make([]string, 0, len(m.MetaItems))
	for _, item := range m.MetaItems {
		if !item.Hidden {
			out = append(out, item.Name)
		}
	}
	return out
}

// EffectiveWatchStatus returns the user's WatchStatus or WatchUnwatched if unset.
func (m MediaItem) EffectiveWatchStatus() WatchStatus {
	if m.UserState == nil || m.UserState.WatchStatus == "" {
		return WatchUnwatched
	}
	return m.UserState.WatchStatus
}

// ProgressCount returns the user's progress count (episodes/pages) or 0 if unset.
func (m MediaItem) ProgressCount() int {
	if m.UserState == nil || m.UserState.ProgressCount < 0 {
		return 0
	}
	return m.UserState.ProgressCount
}

// IsFavorite reports whether the active user marked this item as a favorite.
func (m MediaItem) IsFavorite() bool {
	return m.UserState != nil && m.UserState.IsFavorite
}

// GameOrigin returns whether a game item originates from local storage or an online store.
func (m MediaItem) GameOrigin() GameOrigin {
	if m.Extra != nil {
		if raw, ok := m.Extra["game_origin"].(string); ok {
			if strings.EqualFold(strings.TrimSpace(raw), string(GameOriginStore)) {
				return GameOriginStore
			}
		}
	}
	return GameOriginLocal
}

// GameStoreName returns the external game store name from Extra if present.
func (m MediaItem) GameStoreName() string {
	if m.Extra == nil {
		return ""
	}
	if s, ok := m.Extra["game_store"].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// MediaFile represents a scanned file (video, image, executable, archive) belonging to a MediaItem.
type MediaFile struct {
	ID            int64
	MediaItemID   int64
	FileKind      string
	FileName      string
	RelativePath  string
	FilePath      string
	SeasonNumber  int
	SortIndex     int
	FileSize      int64
	ThumbnailPath string
	LastSeen      string
}

// HasThumbnail reports whether the media file has an associated local thumbnail image path.
func (f MediaFile) HasThumbnail() bool {
	return strings.TrimSpace(f.ThumbnailPath) != ""
}

// EpisodeCode formats a display badge such as S01E001, S01E01, #01, or Datei.
func (f MediaFile) EpisodeCode() string {
	if f.SeasonNumber > 0 && f.SortIndex > 0 {
		if f.SortIndex >= 100 {
			return fmt.Sprintf("S%02dE%03d", f.SeasonNumber, f.SortIndex)
		}
		return fmt.Sprintf("S%02dE%02d", f.SeasonNumber, f.SortIndex)
	}
	if f.SortIndex > 0 {
		return fmt.Sprintf("#%02d", f.SortIndex)
	}
	return "Datei"
}

// FileKindLabel returns a short German badge label for FileKind (used e.g. in game file lists).
func (f MediaFile) FileKindLabel() string {
	switch strings.ToLower(strings.TrimSpace(f.FileKind)) {
	case "executable":
		return "EXE"
	case "installer":
		return "Installer"
	case "archive":
		return "Archiv"
	case "image":
		return "Bild"
	case "video":
		return "Video"
	default:
		return "Datei"
	}
}

// FormattedSize returns a human-readable file size string (B/KB/MB/GB).
func (f MediaFile) FormattedSize() string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case f.FileSize >= gb:
		return fmt.Sprintf("%.2f GB", float64(f.FileSize)/float64(gb))
	case f.FileSize >= mb:
		return fmt.Sprintf("%.1f MB", float64(f.FileSize)/float64(mb))
	case f.FileSize >= kb:
		return fmt.Sprintf("%.0f KB", float64(f.FileSize)/float64(kb))
	default:
		return fmt.Sprintf("%d B", f.FileSize)
	}
}

// MediaMetadata holds normalized metadata returned by a MetadataProvider.
type MediaMetadata struct {
	ExternalSource string
	ExternalID     string
	ExternalURL    string
	Title          string
	TitleEnglish   string
	TitleNative    string
	Description    string
	UnitCount      int
	Score          float64
	Year           int
	Status         string
	Extra          map[string]any
	CoverURL       string
	CoverBytes     []byte
	MetaItems      []MetaItem
}

// MetadataCandidate represents a search candidate when multiple provider matches exist.
type MetadataCandidate struct {
	ExternalID  string
	Title       string
	TitleAlt    string
	Format      string
	Year        int
	UnitCount   int
	CoverURL    string
	ExternalURL string
	Raw         *MediaMetadata
}

// ComparisonItem combines a local directory and/or database record with its sync status.
type ComparisonItem struct {
	FolderName   string
	LocalPath    string
	Status       SyncStatus
	Item         *MediaItem
	SearchTerm   string
	WebSearchURL string
}

// ComparisonReport summarizes the live comparison between a library's RootPath and the database.
type ComparisonReport struct {
	LibraryID         int64
	LibraryName       string
	Items             []ComparisonItem
	RootDir           string
	RootDirError      string
	TotalDB           int
	SyncedCount       int
	NewLocalCount     int
	PathChangedCount  int
	MissingLocalCount int
}

// UnmatchedEntry holds an unresolved local folder awaiting manual external ID/URL input.
type UnmatchedEntry struct {
	FolderName  string
	SearchTerm  string
	WebSearch   string
	ManualInput string
	StatusMsg   string
	IsError     bool
	Resolved    bool
}

// ScanSnapshot provides a thread-safe copy of the scanner state for templates and JSON status responses.
type ScanSnapshot struct {
	LibraryID        int64               `json:"library_id"`
	LibraryName      string              `json:"library_name"`
	Phase            ScanPhase           `json:"phase"`
	CurrentItem      string              `json:"current_item"`
	Processed        int                 `json:"processed"`
	Total            int                 `json:"total"`
	AddedCount       int                 `json:"added_count"`
	UpdatedCount     int                 `json:"updated_count"`
	SkippedCount     int                 `json:"skipped_count"`
	SelectFolder     string              `json:"select_folder,omitempty"`
	SelectSearchTerm string              `json:"select_search_term,omitempty"`
	Candidates       []MetadataCandidate `json:"-"`
	Unmatched        []UnmatchedEntry    `json:"-"`
	UnmatchedCount   int                 `json:"unmatched_count"`
	Logs             []string            `json:"logs,omitempty"`
	LastError        string              `json:"last_error,omitempty"`
}
