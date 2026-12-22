package web

import (
	"encoding/base64"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"anime-indexer/internal/config"
	"anime-indexer/internal/model"
)

// RenderedAction represents a resolved custom URL action safe for rendering in href attributes.
type RenderedAction struct {
	Label string
	URL   template.URL
}

var (
	reURLScheme    = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.-]*)://`)
	blockedSchemes = map[string]bool{
		"javascript": true,
		"data":       true,
		"vbscript":   true,
	}
)

// ValidateCustomURL verifies that raw begins with an explicit scheme:// and is not a dangerous script scheme.
func ValidateCustomURL(raw string) (template.URL, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	m := reURLScheme.FindStringSubmatch(trimmed)
	if len(m) < 2 {
		return "", false
	}
	if blockedSchemes[strings.ToLower(m[1])] {
		return "", false
	}
	return template.URL(trimmed), true
}

// ResolvePublicBaseURL returns cfg.PublicBaseURL (without trailing slash) or derives http(s)://host from r.
func ResolvePublicBaseURL(cfg config.Config, listenAddr string, r *http.Request) string {
	if base := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/"); base != "" {
		return base
	}
	if r == nil {
		if listenAddr == "" {
			listenAddr = config.DefaultListenAddr
		}
		return "http://" + listenAddr
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = listenAddr
	}
	return scheme + "://" + host
}

// MediaPlaylistURL builds the runtime M3U playlist URL for mediaItemID.
func MediaPlaylistURL(baseURL string, mediaItemID int64) string {
	return fmt.Sprintf("%s/media/%d/playlist.m3u", strings.TrimRight(baseURL, "/"), mediaItemID)
}

func encodeQueryValue(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func applyPlaceholders(tmpl string, replacements map[string]string) string {
	out := tmpl
	for key, val := range replacements {
		out = strings.ReplaceAll(out, "{{"+key+"}}", val)
	}
	return out
}

// GameActionContext passes per-client device and installation state into custom URL rendering.
type GameActionContext struct {
	UserID   int64
	DeviceID string
	State    *model.ClientGameState
}

func gameCallbackURL(baseURL string) string {
	return strings.TrimRight(baseURL, "/") + "/api/client/game-state"
}

func itemReplacements(lib model.Library, baseURL string, item *model.MediaItem, gameCtx ...GameActionContext) map[string]string {
	title := item.DisplayTitle()
	folderPath := lib.MapFolderPath(item.FolderName, item.FolderPath)
	playlistURL := MediaPlaylistURL(baseURL, item.ID)
	callbackURL := gameCallbackURL(baseURL)
	itemIDStr := strconv.FormatInt(item.ID, 10)
	malIDStr := strconv.Itoa(item.MALID())

	var (
		userIDStr    = ""
		deviceID     = model.DefaultClientDeviceID
		installState = string(model.GameNotInstalled)
		installPath  = ""
		launchPath   = ""
	)
	if len(gameCtx) > 0 {
		gc := gameCtx[0]
		if gc.UserID > 0 {
			userIDStr = strconv.FormatInt(gc.UserID, 10)
		}
		if d := strings.TrimSpace(gc.DeviceID); d != "" {
			deviceID = d
		}
		if gc.State != nil {
			if gc.State.InstallState != "" {
				installState = string(gc.State.InstallState)
			}
			installPath = gc.State.InstallPath
			launchPath = gc.State.LaunchPath
		}
	}

	return map[string]string{
		"item_id":          itemIDStr,
		"anime_id":         itemIDStr, // alias
		"library_id":       strconv.FormatInt(lib.ID, 10),
		"library_name":     lib.Name,
		"library_name_url": encodeQueryValue(lib.Name),
		"media_type":       string(item.MediaType),
		"external_source":  item.ExternalSource,
		"external_id":      item.ExternalID,
		"anilist_id":       item.ExternalID, // alias
		"mal_id":           malIDStr,
		"title":            title,
		"title_url":        encodeQueryValue(title),
		"folder_name":      item.FolderName,
		"folder_name_url":  encodeQueryValue(item.FolderName),
		"folder_path":      folderPath,
		"folder_path_url":  encodeQueryValue(folderPath),
		"folder_path_b64":  base64.URLEncoding.EncodeToString([]byte(folderPath)),
		"playlist_url":     playlistURL,
		"playlist_url_url": encodeQueryValue(playlistURL),
		"playlist_url_b64": base64.URLEncoding.EncodeToString([]byte(playlistURL)),
		"user_id":          userIDStr,
		"device_id":        deviceID,
		"device_id_url":    encodeQueryValue(deviceID),
		"game_origin":      string(item.GameOrigin()),
		"install_state":    installState,
		"install_path":     installPath,
		"install_path_url": encodeQueryValue(installPath),
		"install_path_b64": base64.URLEncoding.EncodeToString([]byte(installPath)),
		"launch_path":      launchPath,
		"launch_path_url":  encodeQueryValue(launchPath),
		"launch_path_b64":  base64.URLEncoding.EncodeToString([]byte(launchPath)),
		"callback_url":     callbackURL,
		"callback_url_url": encodeQueryValue(callbackURL),
	}
}

// BuildItemActions renders all valid custom actions scoped to the item level.
func BuildItemActions(lib model.Library, baseURL string, item *model.MediaItem, hasFiles bool) []RenderedAction {
	if item == nil {
		return nil
	}
	repl := itemReplacements(lib, baseURL, item)

	var actions []RenderedAction
	for _, ca := range lib.CustomActions {
		scope, ok := model.NormalizeActionScope(ca.Scope)
		if !ok || scope != model.ActionScopeItem {
			continue
		}
		if !hasFiles && strings.Contains(ca.Template, "{{playlist_url") {
			continue
		}
		rendered := applyPlaceholders(ca.Template, repl)
		if safeURL, ok := ValidateCustomURL(rendered); ok && strings.TrimSpace(ca.Label) != "" {
			actions = append(actions, RenderedAction{
				Label: strings.TrimSpace(ca.Label),
				URL:   safeURL,
			})
		}
	}
	return actions
}

// BuildGameInstallActions renders custom URL actions scoped to game installation (ActionScopeGameInstall).
func BuildGameInstallActions(lib model.Library, baseURL string, item *model.MediaItem, ctx GameActionContext) []RenderedAction {
	return buildScopedGameActions(lib, baseURL, item, ctx, model.ActionScopeGameInstall)
}

// BuildGameLaunchActions renders custom URL actions scoped to game launching (ActionScopeGameLaunch).
func BuildGameLaunchActions(lib model.Library, baseURL string, item *model.MediaItem, ctx GameActionContext) []RenderedAction {
	return buildScopedGameActions(lib, baseURL, item, ctx, model.ActionScopeGameLaunch)
}

func buildScopedGameActions(lib model.Library, baseURL string, item *model.MediaItem, ctx GameActionContext, targetScope string) []RenderedAction {
	if item == nil {
		return nil
	}
	repl := itemReplacements(lib, baseURL, item, ctx)

	var actions []RenderedAction
	for _, ca := range lib.CustomActions {
		scope, ok := model.NormalizeActionScope(ca.Scope)
		if !ok || scope != targetScope {
			continue
		}
		if repl["launch_path"] == "" && strings.Contains(ca.Template, "{{launch_path") {
			continue
		}
		if repl["install_path"] == "" && strings.Contains(ca.Template, "{{install_path") {
			continue
		}
		rendered := applyPlaceholders(ca.Template, repl)
		if safeURL, ok := ValidateCustomURL(rendered); ok && strings.TrimSpace(ca.Label) != "" {
			actions = append(actions, RenderedAction{
				Label: strings.TrimSpace(ca.Label),
				URL:   safeURL,
			})
		}
	}
	return actions
}

// BuildFileActions renders all valid custom actions scoped to an individual MediaFile.
func BuildFileActions(lib model.Library, baseURL string, item *model.MediaItem, f model.MediaFile) []RenderedAction {
	if item == nil {
		return nil
	}
	repl := itemReplacements(lib, baseURL, item)
	filePath := lib.MapFilePath(item.FolderName, f.RelativePath, f.FilePath)
	fileIDStr := strconv.FormatInt(f.ID, 10)
	sortStr := strconv.Itoa(f.SortIndex)

	repl["file_id"] = fileIDStr
	repl["episode_id"] = fileIDStr // alias
	repl["sort_index"] = sortStr
	repl["episode_number"] = sortStr // alias
	repl["file_kind"] = f.FileKind
	repl["file_name"] = f.FileName
	repl["file_name_url"] = encodeQueryValue(f.FileName)
	repl["relative_path"] = f.RelativePath
	repl["relative_path_url"] = encodeQueryValue(f.RelativePath)
	repl["file_path"] = filePath
	repl["file_path_url"] = encodeQueryValue(filePath)
	repl["file_path_b64"] = base64.URLEncoding.EncodeToString([]byte(filePath))

	var actions []RenderedAction
	for _, ca := range lib.CustomActions {
		scope, ok := model.NormalizeActionScope(ca.Scope)
		if !ok || scope != model.ActionScopeFile {
			continue
		}
		rendered := applyPlaceholders(ca.Template, repl)
		if safeURL, ok := ValidateCustomURL(rendered); ok && strings.TrimSpace(ca.Label) != "" {
			actions = append(actions, RenderedAction{
				Label: strings.TrimSpace(ca.Label),
				URL:   safeURL,
			})
		}
	}
	return actions
}
