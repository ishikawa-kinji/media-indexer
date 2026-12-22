package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"media-indexer/internal/config"
	"media-indexer/internal/db"
	"media-indexer/internal/model"
	"media-indexer/internal/thumbgen"
)

type libraryPageData struct {
	baseViewData
	Libraries         []model.Library
	ActiveLibraryID   int64
	ActiveLibraryType model.MediaType
	HasGameItems      bool
	Items             []model.MediaItem
	GameStates        map[int64]model.ClientGameState
	KnownDevices      []string
	MetaCounts        []model.MetaItemCount
	InitialTag        string
	Scan              model.ScanSnapshot
}

type fileView struct {
	model.MediaFile
	Actions   []RenderedAction
	IsWatched bool
}

type detailPageData struct {
	baseViewData
	Library            model.Library
	Item               *model.MediaItem
	Files              []fileView
	ItemActions        []RenderedAction
	PlaylistURL        string
	HasThumbnails      bool
	HasVideoFiles      bool
	FFmpegAvailable    bool
	GameState          *model.ClientGameState
	GameInstallActions []RenderedAction
	GameLaunchActions  []RenderedAction
	KnownDevices       []string
}

type managePageData struct {
	baseViewData
	Libraries            []model.Library
	ActiveLibrary        model.Library
	SupportsOnlineSearch bool
	Report               model.ComparisonReport
	Scan                 model.ScanSnapshot
	InitialQuery         string
	MissingMetaCount     int
}

type libraryOptionProvider struct {
	ID                   string
	DisplayName          string
	SupportsOnlineSearch bool
	RequiresAPIKey       bool
}

type librariesPageData struct {
	baseViewData
	Libraries           []model.Library
	LibraryAPIKeyStatus map[int64]string
	Providers           []libraryOptionProvider
	MediaTypes          []struct {
		Value model.MediaType
		Label string
	}
	LibError string
}

type configPageData struct {
	baseViewData
	ConfigPath         string
	FormConfig         config.Config
	FFmpegDetectedPath string
	ConfigError        string
}

type scanPageData struct {
	baseViewData
	Scan model.ScanSnapshot
}

type profilesPageData struct {
	baseViewData
}

var reValidUsername = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,40}$`)

func safeReturnTo(r *http.Request, fallback string) string {
	ret := strings.TrimSpace(r.FormValue("return_to"))
	if strings.HasPrefix(ret, "/") && !strings.HasPrefix(ret, "//") && !strings.HasPrefix(ret, `/\`) {
		return ret
	}
	return fallback
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	_, mediaRepo, libRepo := s.currentState()
	libs, err := libRepo.ListAll(r.Context())
	if err != nil {
		http.Error(w, "Bibliotheken konnten nicht geladen werden: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if len(libs) == 0 {
		setFlash(w, flashOKCookie, "Bitte lege zuerst mindestens eine Bibliothek an.")
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}

	var (
		activeLibID   int64
		activeLibType model.MediaType
	)
	if libStr := strings.TrimSpace(r.URL.Query().Get("lib")); libStr != "" {
		if parsed, parseErr := strconv.ParseInt(libStr, 10, 64); parseErr == nil && parsed > 0 {
			for _, l := range libs {
				if l.ID == parsed {
					activeLibID = parsed
					activeLibType = l.MediaType
					break
				}
			}
		}
	}

	currentUser := currentUserFromContext(r.Context())
	var items []model.MediaItem
	if currentUser != nil {
		items, err = mediaRepo.ListByLibraryForUser(r.Context(), activeLibID, currentUser.ID)
	} else {
		items, err = mediaRepo.ListByLibrary(r.Context(), activeLibID)
	}

	okMsg, errMsg := popFlash(w, r)
	if err != nil && errMsg == "" {
		errMsg = fmt.Sprintf("Bibliothek konnte nicht geladen werden: %v", err)
	}

	hasGames := activeLibType == model.MediaTypeGame
	if !hasGames {
		for _, it := range items {
			if it.MediaType == model.MediaTypeGame {
				hasGames = true
				break
			}
		}
	}

	base := s.newBaseViewData(r, "Bibliothek", "library")
	base.FlashOK = okMsg
	base.FlashErr = errMsg

	var (
		gameStates   map[int64]model.ClientGameState
		knownDevices []string
	)
	if currentUser != nil && hasGames {
		if gsRepo := s.currentGameStateRepo(); gsRepo != nil {
			if loadedStates, gsErr := gsRepo.ListByLibraryForClient(r.Context(), activeLibID, currentUser.ID, base.ActiveDeviceID); gsErr == nil {
				gameStates = loadedStates
			}
			if devs, devErr := gsRepo.ListDevicesForUser(r.Context(), currentUser.ID); devErr == nil {
				knownDevices = devs
			}
		}
	}

	metaCounts, metaErr := mediaRepo.ListVisibleMetaItemCounts(r.Context(), activeLibID)
	if metaErr != nil && errMsg == "" {
		base.FlashErr = fmt.Sprintf("Tags konnten nicht geladen werden: %v", metaErr)
	}

	sort.Slice(items, func(i, j int) bool {
		return strings.ToLower(items[i].DisplayTitle()) < strings.ToLower(items[j].DisplayTitle())
	})

	s.renderPage(w, r, "library", libraryPageData{
		baseViewData:      base,
		Libraries:         libs,
		ActiveLibraryID:   activeLibID,
		ActiveLibraryType: activeLibType,
		HasGameItems:      hasGames,
		Items:             items,
		GameStates:        gameStates,
		KnownDevices:      knownDevices,
		MetaCounts:        metaCounts,
		InitialTag:        strings.TrimSpace(r.URL.Query().Get("tag")),
		Scan:              s.scanner.Snapshot(),
	})
}

func (s *Server) handleMediaDetail(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}

	cfg, mediaRepo, libRepo := s.currentState()
	currentUser := currentUserFromContext(r.Context())
	var item *model.MediaItem
	if currentUser != nil {
		item, err = mediaRepo.GetByIDForUser(r.Context(), id, currentUser.ID)
	} else {
		item, err = mediaRepo.GetByID(r.Context(), id)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "Eintrag konnte nicht geladen werden", http.StatusInternalServerError)
		return
	}

	lib, err := libRepo.GetByID(r.Context(), item.LibraryID)
	if err != nil {
		http.Error(w, "Zugehörige Bibliothek nicht gefunden", http.StatusInternalServerError)
		return
	}
	effLib, _ := cfg.ApplyLibraryOverrides(*lib)

	rawFiles, fileErr := mediaRepo.ListFilesByMediaID(r.Context(), item.ID)
	okMsg, errMsg := popFlash(w, r)
	if fileErr != nil && errMsg == "" {
		errMsg = fmt.Sprintf("Dateien konnten nicht geladen werden: %v", fileErr)
	}

	baseURL := ResolvePublicBaseURL(cfg, cfg.EffectiveListenAddr(), r)
	progress := item.ProgressCount()
	fileViews := make([]fileView, 0, len(rawFiles))
	hasVideo := false
	hasThumbs := false
	hasMultiSeason := false
	for _, f := range rawFiles {
		if f.SeasonNumber > 0 {
			hasMultiSeason = true
			break
		}
	}
	seqIdx := 0
	for _, f := range rawFiles {
		if f.FileKind == "video" {
			hasVideo = true
		}
		if f.HasThumbnail() {
			hasThumbs = true
		}
		watched := false
		if hasMultiSeason {
			if f.SeasonNumber > 0 || f.SortIndex > 0 {
				seqIdx++
				watched = seqIdx <= progress
			}
		} else {
			watched = f.SortIndex > 0 && f.SortIndex <= progress
		}
		fileViews = append(fileViews, fileView{
			MediaFile: f,
			Actions:   BuildFileActions(effLib, baseURL, item, f),
			IsWatched: watched,
		})
	}

	playlistURL := ""
	if hasVideo {
		playlistURL = MediaPlaylistURL(baseURL, item.ID)
	}

	base := s.newBaseViewData(r, item.DisplayTitle(), "library")
	base.FlashOK = okMsg
	base.FlashErr = errMsg

	var (
		gameState          *model.ClientGameState
		gameInstallActions []RenderedAction
		gameLaunchActions  []RenderedAction
		knownDevices       []string
	)
	if effLib.MediaType == model.MediaTypeGame {
		var uid int64
		if currentUser != nil {
			uid = currentUser.ID
		}
		st := model.ClientGameState{
			UserID:       uid,
			DeviceID:     base.ActiveDeviceID,
			MediaItemID:  item.ID,
			InstallState: model.GameNotInstalled,
		}
		if currentUser != nil {
			if gsRepo := s.currentGameStateRepo(); gsRepo != nil {
				if existing, gsErr := gsRepo.Get(r.Context(), currentUser.ID, base.ActiveDeviceID, item.ID); gsErr == nil && existing != nil {
					st = *existing
				}
				if devs, devErr := gsRepo.ListDevicesForUser(r.Context(), currentUser.ID); devErr == nil {
					knownDevices = devs
				}
			}
		}
		gameState = &st
		gameCtx := GameActionContext{
			UserID:   uid,
			DeviceID: base.ActiveDeviceID,
			State:    gameState,
		}
		gameInstallActions = BuildGameInstallActions(effLib, baseURL, item, gameCtx)
		gameLaunchActions = BuildGameLaunchActions(effLib, baseURL, item, gameCtx)
	}

	ffmpegAvailable := thumbgen.ResolveFFmpegPath(cfg.FFmpegPath) != ""
	s.renderPage(w, r, "detail", detailPageData{
		baseViewData:       base,
		Library:            effLib,
		Item:               item,
		Files:              fileViews,
		ItemActions:        BuildItemActions(effLib, baseURL, item, hasVideo),
		PlaylistURL:        playlistURL,
		HasThumbnails:      hasThumbs,
		HasVideoFiles:      hasVideo,
		FFmpegAvailable:    ffmpegAvailable,
		GameState:          gameState,
		GameInstallActions: gameInstallActions,
		GameLaunchActions:  gameLaunchActions,
		KnownDevices:       knownDevices,
	})
}

func (s *Server) handleMediaFileThumb(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.NotFound(w, r)
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	fileID, err := strconv.ParseInt(r.PathValue("fileID"), 10, 64)
	if err != nil || fileID <= 0 {
		http.NotFound(w, r)
		return
	}

	cfg, mediaRepo, _ := s.currentState()
	f, err := mediaRepo.GetFileByID(r.Context(), id, fileID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "Thumbnail konnte nicht geladen werden", http.StatusInternalServerError)
		return
	}

	thumbPath := f.ThumbnailPath
	validThumb := false
	if strings.TrimSpace(thumbPath) != "" {
		if info, statErr := os.Stat(thumbPath); statErr == nil && !info.IsDir() {
			validThumb = true
		}
	}

	if !validThumb && f.FileKind == "video" {
		if ffmpegBin := thumbgen.ResolveFFmpegPath(cfg.FFmpegPath); ffmpegBin != "" {
			if genPath, genErr := s.scanner.ThumbGenerator().EnsureCachedThumbnail(r.Context(), ffmpegBin, cfg.ThumbCacheDir(), f.FilePath); genErr == nil && genPath != "" {
				_ = mediaRepo.UpdateFileThumbnailPath(r.Context(), id, fileID, genPath)
				thumbPath = genPath
				validThumb = true
			}
		}
	}

	if !validThumb {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeFile(w, r, thumbPath)
}

func (s *Server) handleMediaFile(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.NotFound(w, r)
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	fileID, err := strconv.ParseInt(r.PathValue("fileID"), 10, 64)
	if err != nil || fileID <= 0 {
		http.NotFound(w, r)
		return
	}

	_, mediaRepo, _ := s.currentState()
	f, err := mediaRepo.GetFileByID(r.Context(), id, fileID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "Datei konnte nicht geladen werden", http.StatusInternalServerError)
		return
	}
	if f.FileKind != "image" {
		http.NotFound(w, r)
		return
	}
	info, err := os.Stat(f.FilePath)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeFile(w, r, f.FilePath)
}

func (s *Server) handleMediaPlaylist(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.NotFound(w, r)
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}

	cfg, mediaRepo, libRepo := s.currentState()
	item, err := mediaRepo.GetByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	lib, err := libRepo.GetByID(r.Context(), item.LibraryID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	effLib, _ := cfg.ApplyLibraryOverrides(*lib)

	files, err := mediaRepo.ListFilesByMediaID(r.Context(), item.ID)
	if err != nil || len(files) == 0 {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="media-%d.m3u"`, item.ID))
	w.Header().Set("Cache-Control", "no-store")

	var buf strings.Builder
	buf.WriteString("#EXTM3U\n")
	displayTitle := item.DisplayTitle()
	for _, f := range files {
		if f.FileKind != "video" {
			continue
		}
		mappedPath := effLib.MapFilePath(item.FolderName, f.RelativePath, f.FilePath)
		buf.WriteString(fmt.Sprintf("#EXTINF:-1,%s - %s\n%s\n", displayTitle, f.FileName, mappedPath))
	}
	_, _ = w.Write([]byte(buf.String()))
}

func (s *Server) handleManage(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	_, _, libRepo := s.currentState()
	libs, err := libRepo.ListAll(r.Context())
	if err != nil {
		http.Error(w, "Bibliotheken konnten nicht geladen werden: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if len(libs) == 0 {
		setFlash(w, flashOKCookie, "Bitte lege zuerst eine Bibliothek an.")
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}

	activeLib := libs[0]
	if libStr := strings.TrimSpace(r.URL.Query().Get("lib")); libStr != "" {
		if parsed, parseErr := strconv.ParseInt(libStr, 10, 64); parseErr == nil && parsed > 0 {
			for _, l := range libs {
				if l.ID == parsed {
					activeLib = l
					break
				}
			}
		}
	}

	report, err := s.scanner.Compare(r.Context(), activeLib.ID)
	okMsg, errMsg := popFlash(w, r)
	if err != nil && errMsg == "" {
		errMsg = fmt.Sprintf("Vergleich fehlgeschlagen: %v", err)
	}

	supportsOnline := true
	if prov, ok := s.registry.Get(activeLib.Provider); ok {
		supportsOnline = prov.SupportsOnlineSearch()
	}

	missingMeta := 0
	if supportsOnline {
		for _, item := range report.Items {
			if item.Item != nil && item.Item.ExternalID != "" && len(item.Item.MetaItems) == 0 {
				missingMeta++
			}
		}
	}

	base := s.newBaseViewData(r, "Verwalten", "manage")
	base.FlashOK = okMsg
	base.FlashErr = errMsg

	s.renderPage(w, r, "manage", managePageData{
		baseViewData:         base,
		Libraries:            libs,
		ActiveLibrary:        activeLib,
		SupportsOnlineSearch: supportsOnline,
		Report:               report,
		Scan:                 s.scanner.Snapshot(),
		InitialQuery:         strings.TrimSpace(r.URL.Query().Get("q")),
		MissingMetaCount:     missingMeta,
	})
}

func (s *Server) buildLibrariesPageData(r *http.Request, libs []model.Library, libErr string) librariesPageData {
	cfg, _, _ := s.currentState()
	apiStatus := make(map[int64]string, len(libs))
	for _, lib := range libs {
		prov, ok := s.registry.Get(lib.Provider)
		if !ok || !prov.RequiresAPIKey() {
			continue
		}
		_, key := cfg.ApplyLibraryOverrides(lib)
		if key != "" {
			apiStatus[lib.ID] = "ok"
		} else {
			apiStatus[lib.ID] = "missing"
		}
	}

	var providers []libraryOptionProvider
	for _, p := range s.registry.List() {
		providers = append(providers, libraryOptionProvider{
			ID:                   p.ID(),
			DisplayName:          p.DisplayName(),
			SupportsOnlineSearch: p.SupportsOnlineSearch(),
			RequiresAPIKey:       p.RequiresAPIKey(),
		})
	}
	mediaTypes := []struct {
		Value model.MediaType
		Label string
	}{
		{model.MediaTypeAnime, model.MediaTypeLabel(model.MediaTypeAnime)},
		{model.MediaTypeSeries, model.MediaTypeLabel(model.MediaTypeSeries)},
		{model.MediaTypeMovie, model.MediaTypeLabel(model.MediaTypeMovie)},
		{model.MediaTypeVideo, model.MediaTypeLabel(model.MediaTypeVideo)},
		{model.MediaTypeGame, model.MediaTypeLabel(model.MediaTypeGame)},
		{model.MediaTypeGallery, model.MediaTypeLabel(model.MediaTypeGallery)},
	}
	base := s.newBaseViewData(r, "Bibliotheken", "libraries")
	return librariesPageData{
		baseViewData:        base,
		Libraries:           libs,
		LibraryAPIKeyStatus: apiStatus,
		Providers:           providers,
		MediaTypes:          mediaTypes,
		LibError:            libErr,
	}
}

func (s *Server) handleLibrariesPage(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}
	_, _, libRepo := s.currentState()
	libs, err := libRepo.ListAll(r.Context())
	okMsg, errMsg := popFlash(w, r)
	if err != nil && errMsg == "" {
		errMsg = err.Error()
	}

	data := s.buildLibrariesPageData(r, libs, "")
	data.FlashOK = okMsg
	data.FlashErr = errMsg
	s.renderPage(w, r, "libraries", data)
}

func parseLibraryForm(r *http.Request) (model.Library, string) {
	if err := r.ParseForm(); err != nil {
		return model.Library{}, "Ungültige Formulardaten."
	}

	lib := model.Library{
		Name:                strings.TrimSpace(r.FormValue("name")),
		MediaType:           model.MediaType(strings.TrimSpace(r.FormValue("media_type"))),
		Provider:            strings.TrimSpace(r.FormValue("provider")),
		RootPath:            strings.TrimSpace(r.FormValue("root_path")),
		ClientRootPath:      strings.TrimSpace(r.FormValue("client_root_path")),
		ClientPathSeparator: strings.TrimSpace(r.FormValue("client_path_separator")),
	}
	if lib.Name == "" {
		return lib, "Bibliotheksname darf nicht leer sein."
	}
	if !model.ValidMediaType(string(lib.MediaType)) {
		return lib, "Ungültiger Medientyp."
	}
	if lib.Provider == "" {
		return lib, "Provider darf nicht leer sein."
	}
	if lib.RootPath == "" {
		return lib, "Verzeichnispfad darf nicht leer sein."
	}
	info, err := os.Stat(lib.RootPath)
	if err != nil || !info.IsDir() {
		return lib, fmt.Sprintf("Verzeichnis '%s' existiert nicht oder ist nicht erreichbar.", lib.RootPath)
	}
	if _, err := os.ReadDir(lib.RootPath); err != nil {
		return lib, fmt.Sprintf("Verzeichnis '%s' ist nicht lesbar: %v", lib.RootPath, err)
	}

	labels := r.Form["action_label"]
	scopes := r.Form["action_scope"]
	templates := r.Form["action_template"]

	for i := 0; i < len(labels) || i < len(scopes) || i < len(templates); i++ {
		lbl := ""
		if i < len(labels) {
			lbl = strings.TrimSpace(labels[i])
		}
		sc := ""
		if i < len(scopes) {
			sc = strings.TrimSpace(scopes[i])
		}
		tmpl := ""
		if i < len(templates) {
			tmpl = strings.TrimSpace(templates[i])
		}
		if lbl == "" && tmpl == "" {
			continue
		}
		if lbl == "" || tmpl == "" {
			return lib, "Jede Custom-Aktion benötigt sowohl einen Namen (Label) als auch eine URL-Vorlage."
		}
		normScope, ok := model.NormalizeActionScope(sc)
		if !ok {
			return lib, fmt.Sprintf("Ungültiger Geltungsbereich für Aktion '%s'.", lbl)
		}
		if _, ok := ValidateCustomURL(tmpl); !ok {
			return lib, fmt.Sprintf("Ungültiges URL-Schema in Aktion '%s' (z. B. trp://... verwenden).", lbl)
		}
		lib.CustomActions = append(lib.CustomActions, model.CustomAction{
			Label:    lbl,
			Scope:    normScope,
			Template: tmpl,
		})
	}

	return lib, ""
}

func (s *Server) handleLibraryCreate(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	lib, valErr := parseLibraryForm(r)
	if valErr != "" {
		setFlash(w, flashErrCookie, valErr)
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}
	if _, ok := s.registry.Get(lib.Provider); !ok {
		setFlash(w, flashErrCookie, fmt.Sprintf("Unbekannter Provider '%s'.", lib.Provider))
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}

	_, _, libRepo := s.currentState()
	created, err := libRepo.Create(r.Context(), lib)
	if err != nil {
		setFlash(w, flashErrCookie, err.Error())
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}

	setFlash(w, flashOKCookie, fmt.Sprintf("Bibliothek '%s' angelegt.", created.Name))
	http.Redirect(w, r, "/libraries", http.StatusSeeOther)
}

func (s *Server) handleLibraryUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		setFlash(w, flashErrCookie, "Ungültige Bibliotheks-ID.")
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}

	lib, valErr := parseLibraryForm(r)
	if valErr != "" {
		setFlash(w, flashErrCookie, valErr)
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}
	if _, ok := s.registry.Get(lib.Provider); !ok {
		setFlash(w, flashErrCookie, fmt.Sprintf("Unbekannter Provider '%s'.", lib.Provider))
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}
	lib.ID = id

	_, _, libRepo := s.currentState()
	if err := libRepo.Update(r.Context(), lib); err != nil {
		setFlash(w, flashErrCookie, err.Error())
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}

	setFlash(w, flashOKCookie, fmt.Sprintf("Bibliothek '%s' aktualisiert.", lib.Name))
	http.Redirect(w, r, "/libraries", http.StatusSeeOther)
}

func (s *Server) handleLibraryDelete(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		setFlash(w, flashErrCookie, "Ungültige Bibliotheks-ID.")
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}

	if snap := s.scanner.Snapshot(); snap.LibraryID == id && snap.Phase != model.PhaseIdle {
		setFlash(w, flashErrCookie, "Bibliothek kann nicht während eines aktiven Scans gelöscht werden.")
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}

	_, _, libRepo := s.currentState()
	if err := libRepo.DeleteByID(r.Context(), id); err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Löschen fehlgeschlagen: %v", err))
	} else {
		setFlash(w, flashOKCookie, "Bibliothek samt Einträgen entfernt.")
	}
	http.Redirect(w, r, "/libraries", http.StatusSeeOther)
}

func (s *Server) handleConfigForm(w http.ResponseWriter, r *http.Request) {
	cfg, _, _ := s.currentState()
	if strings.TrimSpace(cfg.DBPath) == "" {
		cfg.DBPath = config.DefaultDBPath
	}
	okMsg, errMsg := popFlash(w, r)
	base := s.newBaseViewData(r, "Konfiguration", "config")
	base.FlashOK = okMsg
	base.FlashErr = errMsg

	s.renderPage(w, r, "config", configPageData{
		baseViewData:       base,
		ConfigPath:         s.configPath,
		FormConfig:         cfg,
		FFmpegDetectedPath: thumbgen.ResolveFFmpegPath(cfg.FFmpegPath),
	})
}

func (s *Server) handleConfigSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Formulardaten", http.StatusBadRequest)
		return
	}

	oldCfg, _, _ := s.currentState()
	newCfg := config.Config{
		DBPath:        strings.TrimSpace(r.FormValue("db_path")),
		ListenAddr:    oldCfg.ListenAddr,
		PublicBaseURL: strings.TrimSpace(r.FormValue("public_base_url")),
		FFmpegPath:    strings.TrimSpace(r.FormValue("ffmpeg_path")),
		Libraries:     oldCfg.Libraries,
	}

	renderWithError := func(msg string) {
		base := s.newBaseViewData(r, "Konfiguration", "config")
		s.renderPage(w, r, "config", configPageData{
			baseViewData:       base,
			ConfigPath:         s.configPath,
			FormConfig:         newCfg,
			FFmpegDetectedPath: thumbgen.ResolveFFmpegPath(newCfg.FFmpegPath),
			ConfigError:        msg,
		})
	}

	if err := newCfg.Validate(); err != nil {
		renderWithError(err.Error())
		return
	}

	sqlDB, err := db.Open(newCfg.DBPath)
	if err != nil {
		renderWithError(fmt.Sprintf("Datenbank konnte nicht geöffnet werden: %v", err))
		return
	}
	newMediaRepo := db.NewMediaRepository(sqlDB)
	newLibRepo := db.NewLibraryRepository(sqlDB)

	if err := s.swapConfigAndRepos(newCfg, newMediaRepo, newLibRepo); err != nil {
		_ = newMediaRepo.Close()
		renderWithError(err.Error())
		return
	}

	if err := config.Save(s.configPath, newCfg); err != nil {
		renderWithError(fmt.Sprintf("Konfiguration konnte nicht gespeichert werden: %v", err))
		return
	}

	libs, _ := newLibRepo.ListAll(r.Context())
	if len(libs) == 0 {
		setFlash(w, flashOKCookie, "Datenbank verbunden. Lege jetzt deine erste Bibliothek an.")
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}

	setFlash(w, flashOKCookie, "Konfiguration gespeichert und geladen.")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleScanPage(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	okMsg, errMsg := popFlash(w, r)
	base := s.newBaseViewData(r, "Scan & Nachbearbeitung", "scan")
	base.FlashOK = okMsg
	base.FlashErr = errMsg

	s.renderPage(w, r, "scan", scanPageData{
		baseViewData: base,
		Scan:         s.scanner.Snapshot(),
	})
}

func (s *Server) resolveTargetLibraryID(r *http.Request) int64 {
	if id, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("library_id")), 10, 64); err == nil && id > 0 {
		return id
	}
	_, _, libRepo := s.currentState()
	if libRepo != nil {
		if libs, err := libRepo.ListAll(r.Context()); err == nil && len(libs) > 0 {
			return libs[0].ID
		}
	}
	return 0
}

func (s *Server) handleScanStart(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}
	libID := s.resolveTargetLibraryID(r)
	if libID <= 0 {
		setFlash(w, flashErrCookie, "Keine Bibliothek vorhanden.")
		http.Redirect(w, r, "/libraries", http.StatusSeeOther)
		return
	}
	if err := s.scanner.StartScan(libID); err != nil {
		setFlash(w, flashErrCookie, err.Error())
		http.Redirect(w, r, "/scan", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/scan", http.StatusSeeOther)
}

func (s *Server) handleScanCancel(w http.ResponseWriter, r *http.Request) {
	s.scanner.CancelScan()
	setFlash(w, flashOKCookie, "Scan wurde abgebrochen.")
	http.Redirect(w, r, "/scan", http.StatusSeeOther)
}

func (s *Server) handleScanSelect(w http.ResponseWriter, r *http.Request) {
	s.scanner.SubmitSelection(strings.TrimSpace(r.FormValue("id")))
	http.Redirect(w, r, "/scan", http.StatusSeeOther)
}

func (s *Server) handleScanResolveBatch(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		setFlash(w, flashErrCookie, "Formulardaten konnten nicht gelesen werden.")
		http.Redirect(w, r, "/scan", http.StatusSeeOther)
		return
	}

	folders := r.Form["folder_name"]
	rawInputs := r.Form["external_input"]
	inputs := make(map[string]string, len(folders))
	for i, folder := range folders {
		val := ""
		if i < len(rawInputs) {
			val = rawInputs[i]
		}
		inputs[folder] = val
	}

	resolved, errCount, err := s.scanner.ResolveBatch(r.Context(), inputs)
	if err != nil {
		setFlash(w, flashErrCookie, err.Error())
		http.Redirect(w, r, "/scan", http.StatusSeeOther)
		return
	}

	if errCount > 0 {
		setFlash(w, flashErrCookie, fmt.Sprintf("%d Eintrag/Einträge übernommen, %d fehlerhaft – bitte korrigieren.", resolved, errCount))
	} else if resolved > 0 {
		setFlash(w, flashOKCookie, fmt.Sprintf("%d Eintrag/Einträge erfolgreich übernommen.", resolved))
	} else {
		setFlash(w, flashErrCookie, "Keine ID oder URL eingetragen.")
	}

	if s.scanner.Snapshot().Phase == model.PhaseIdle {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/scan", http.StatusSeeOther)
}

func (s *Server) handleScanFinish(w http.ResponseWriter, r *http.Request) {
	s.scanner.FinishUnmatched()
	setFlash(w, flashOKCookie, "Nachbearbeitung abgeschlossen.")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleBackfillMeta(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}
	libID := s.resolveTargetLibraryID(r)
	if libID <= 0 {
		setFlash(w, flashErrCookie, "Keine Bibliothek ausgewählt.")
		http.Redirect(w, r, "/manage", http.StatusSeeOther)
		return
	}
	if err := s.scanner.StartMetaBackfill(libID); err != nil {
		setFlash(w, flashErrCookie, err.Error())
		http.Redirect(w, r, fmt.Sprintf("/manage?lib=%d", libID), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/scan", http.StatusSeeOther)
}

func (s *Server) handleScanFiles(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}
	libID := s.resolveTargetLibraryID(r)
	if libID <= 0 {
		setFlash(w, flashErrCookie, "Keine Bibliothek ausgewählt.")
		http.Redirect(w, r, "/manage", http.StatusSeeOther)
		return
	}
	if err := s.scanner.StartFileScan(libID); err != nil {
		setFlash(w, flashErrCookie, err.Error())
		http.Redirect(w, r, fmt.Sprintf("/manage?lib=%d", libID), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/scan", http.StatusSeeOther)
}

func (s *Server) handleFolderResolve(w http.ResponseWriter, r *http.Request) {
	libID := s.resolveTargetLibraryID(r)
	folderName := strings.TrimSpace(r.FormValue("folder_name"))
	rawInput := strings.TrimSpace(r.FormValue("external_input"))

	item, err := s.scanner.ResolveSingleFolder(r.Context(), libID, folderName, rawInput)
	if err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Zuordnung für '%s' fehlgeschlagen: %v", folderName, err))
	} else {
		setFlash(w, flashOKCookie, fmt.Sprintf("'%s' wurde '%s' (#%s) zugeordnet.", folderName, item.DisplayTitle(), item.ExternalID))
	}
	http.Redirect(w, r, safeReturnTo(r, fmt.Sprintf("/manage?lib=%d", libID)), http.StatusSeeOther)
}

func (s *Server) handleManageResolveLocal(w http.ResponseWriter, r *http.Request) {
	libID := s.resolveTargetLibraryID(r)
	folderName := strings.TrimSpace(r.FormValue("folder_name"))

	item, err := s.scanner.ResolveFolderLocally(r.Context(), libID, folderName)
	if err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Lokale Übernahme für '%s' fehlgeschlagen: %v", folderName, err))
	} else {
		setFlash(w, flashOKCookie, fmt.Sprintf("'%s' lokal als '%s' übernommen.", folderName, item.DisplayTitle()))
	}
	http.Redirect(w, r, safeReturnTo(r, fmt.Sprintf("/manage?lib=%d", libID)), http.StatusSeeOther)
}

func (s *Server) handleScanResolveLocal(w http.ResponseWriter, r *http.Request) {
	folderName := strings.TrimSpace(r.FormValue("folder_name"))
	if err := s.scanner.ResolveUnmatchedLocally(r.Context(), folderName); err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Lokale Übernahme für '%s' fehlgeschlagen: %v", folderName, err))
	} else {
		setFlash(w, flashOKCookie, fmt.Sprintf("'%s' lokal übernommen.", folderName))
	}
	if s.scanner.Snapshot().Phase == model.PhaseIdle {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/scan", http.StatusSeeOther)
}

func (s *Server) handleMediaScanFiles(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	count, err := s.scanner.ScanFilesForItem(r.Context(), id)
	if err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Datei-Scan fehlgeschlagen: %v", err))
	} else {
		setFlash(w, flashOKCookie, fmt.Sprintf("%d Datei(en) erfasst.", count))
	}
	http.Redirect(w, r, safeReturnTo(r, fmt.Sprintf("/media/%d", id)), http.StatusSeeOther)
}

func (s *Server) handleMediaGenerateCover(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if err := s.scanner.GenerateCoverFromVideo(r.Context(), id); err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Cover-Erzeugung fehlgeschlagen: %v", err))
	} else {
		setFlash(w, flashOKCookie, "Cover erfolgreich aus Video erzeugt.")
	}
	http.Redirect(w, r, safeReturnTo(r, fmt.Sprintf("/media/%d", id)), http.StatusSeeOther)
}

func (s *Server) handleMediaGenerateThumbs(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	count, err := s.scanner.GenerateThumbnailsForItem(r.Context(), id)
	if err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Thumbnail-Erzeugung fehlgeschlagen: %v", err))
	} else {
		setFlash(w, flashOKCookie, fmt.Sprintf("%d Thumbnail(s) erzeugt.", count))
	}
	http.Redirect(w, r, safeReturnTo(r, fmt.Sprintf("/media/%d", id)), http.StatusSeeOther)
}

func (s *Server) handleMediaRefresh(w http.ResponseWriter, r *http.Request) {
	target := safeReturnTo(r, "/manage")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		setFlash(w, flashErrCookie, "Ungültige Medien-ID.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	item, err := s.scanner.RefreshItem(r.Context(), id)
	if err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Aktualisierung fehlgeschlagen: %v", err))
	} else {
		setFlash(w, flashOKCookie, fmt.Sprintf("'%s' wurde aktualisiert.", item.DisplayTitle()))
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) handleMediaReassign(w http.ResponseWriter, r *http.Request) {
	target := safeReturnTo(r, "/manage")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		setFlash(w, flashErrCookie, "Ungültige Medien-ID.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	rawInput := strings.TrimSpace(r.FormValue("external_input"))
	item, err := s.scanner.ReassignItem(r.Context(), id, rawInput)
	if err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Korrektur fehlgeschlagen: %v", err))
	} else {
		setFlash(w, flashOKCookie, fmt.Sprintf("'%s' neu zugeordnet auf '%s' (#%s).", item.FolderName, item.DisplayTitle(), item.ExternalID))
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) handleMediaDelete(w http.ResponseWriter, r *http.Request) {
	target := safeReturnTo(r, "/manage")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		setFlash(w, flashErrCookie, "Ungültige Medien-ID.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := s.scanner.DeleteItem(r.Context(), id); err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Löschen fehlgeschlagen: %v", err))
	} else {
		setFlash(w, flashOKCookie, "Eintrag aus der Datenbank entfernt.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) handlePruneMissing(w http.ResponseWriter, r *http.Request) {
	libID := s.resolveTargetLibraryID(r)
	deleted, err := s.scanner.PruneMissing(r.Context(), libID)
	if err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Bereinigung fehlgeschlagen: %v", err))
	} else {
		setFlash(w, flashOKCookie, fmt.Sprintf("%d lokal fehlende Einträge wurden entfernt.", deleted))
	}
	http.Redirect(w, r, safeReturnTo(r, fmt.Sprintf("/manage?lib=%d", libID)), http.StatusSeeOther)
}

func (s *Server) handleMediaStateUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	target := safeReturnTo(r, fmt.Sprintf("/media/%d", id))

	currentUser := currentUserFromContext(r.Context())
	userRepo := s.currentUserRepo()
	_, mediaRepo, _ := s.currentState()
	if currentUser == nil || userRepo == nil || mediaRepo == nil {
		setFlash(w, flashErrCookie, "Benutzerprofil konnte nicht geladen werden.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	item, err := mediaRepo.GetByIDForUser(r.Context(), id, currentUser.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		setFlash(w, flashErrCookie, fmt.Sprintf("Eintrag konnte nicht geladen werden: %v", err))
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	state := model.UserMediaState{
		UserID:      currentUser.ID,
		MediaItemID: item.ID,
		WatchStatus: item.EffectiveWatchStatus(),
	}
	if item.UserState != nil {
		state = *item.UserState
		state.UserID = currentUser.ID
		state.MediaItemID = item.ID
	}

	action := strings.TrimSpace(r.FormValue("action"))
	switch action {
	case "inc_progress":
		state.ProgressCount++
		if item.UnitCount > 0 && state.ProgressCount >= item.UnitCount {
			state.ProgressCount = item.UnitCount
			state.WatchStatus = model.WatchCompleted
		} else if state.WatchStatus == model.WatchUnwatched || state.WatchStatus == model.WatchPlanToWatch {
			state.WatchStatus = model.WatchWatching
		}
	case "toggle_favorite":
		state.IsFavorite = !state.IsFavorite
	default:
		statusRaw := strings.TrimSpace(r.FormValue("watch_status"))
		if !model.ValidWatchStatus(statusRaw) {
			setFlash(w, flashErrCookie, "Ungültiger Status.")
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		state.WatchStatus = model.WatchStatus(statusRaw)

		if progStr := strings.TrimSpace(r.FormValue("progress_count")); progStr != "" {
			progVal, convErr := strconv.Atoi(progStr)
			if convErr != nil || progVal < 0 {
				setFlash(w, flashErrCookie, "Fortschritt muss eine Zahl ≥ 0 sein.")
				http.Redirect(w, r, target, http.StatusSeeOther)
				return
			}
			state.ProgressCount = progVal
		}
		if state.WatchStatus == model.WatchCompleted && item.UnitCount > 0 && state.ProgressCount == 0 {
			state.ProgressCount = item.UnitCount
		}
		if favRaw := strings.TrimSpace(r.FormValue("is_favorite")); favRaw != "" {
			state.IsFavorite = favRaw == "1" || strings.EqualFold(favRaw, "true") || strings.EqualFold(favRaw, "on")
		}
	}

	if err := userRepo.UpsertMediaState(r.Context(), state); err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Status konnte nicht gespeichert werden: %v", err))
	} else {
		setFlash(w, flashOKCookie, "Persönlicher Status gespeichert.")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) handleProfilesPage(w http.ResponseWriter, r *http.Request) {
	if !s.multiUser {
		http.NotFound(w, r)
		return
	}
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	okMsg, errMsg := popFlash(w, r)
	base := s.newBaseViewData(r, "Profile", "profiles")
	base.FlashOK = okMsg
	base.FlashErr = errMsg

	s.renderPage(w, r, "profiles", profilesPageData{baseViewData: base})
}

func (s *Server) handleProfileCreate(w http.ResponseWriter, r *http.Request) {
	if !s.multiUser {
		http.NotFound(w, r)
		return
	}
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	username := strings.TrimSpace(r.FormValue("username"))
	displayName := strings.TrimSpace(r.FormValue("display_name"))
	if !reValidUsername.MatchString(username) {
		setFlash(w, flashErrCookie, "Ungültiger Benutzername (erlaubt: Buchstaben, Ziffern, . _ -, max. 40 Zeichen).")
		http.Redirect(w, r, "/profiles", http.StatusSeeOther)
		return
	}

	userRepo := s.currentUserRepo()
	if userRepo == nil {
		setFlash(w, flashErrCookie, "Datenbank ist nicht geöffnet.")
		http.Redirect(w, r, "/profiles", http.StatusSeeOther)
		return
	}

	created, err := userRepo.CreateUser(r.Context(), username, displayName)
	if err != nil {
		setFlash(w, flashErrCookie, err.Error())
		http.Redirect(w, r, "/profiles", http.StatusSeeOther)
		return
	}

	setActiveUserCookie(w, created.ID)
	setFlash(w, flashOKCookie, fmt.Sprintf("Profil '%s' angelegt und aktiviert.", created.Label()))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleProfileSwitch(w http.ResponseWriter, r *http.Request) {
	if !s.multiUser {
		http.NotFound(w, r)
		return
	}
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	target := safeReturnTo(r, "/")
	userID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("user_id")), 10, 64)
	if err != nil || userID <= 0 {
		setFlash(w, flashErrCookie, "Ungültiges Profil.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	userRepo := s.currentUserRepo()
	if userRepo == nil {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}

	selected, err := userRepo.GetByID(r.Context(), userID)
	if err != nil {
		setFlash(w, flashErrCookie, "Profil nicht gefunden.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	setActiveUserCookie(w, selected.ID)
	setFlash(w, flashOKCookie, fmt.Sprintf("Aktives Profil: %s", selected.Label()))
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	_, mediaRepo, _ := s.currentState()
	if mediaRepo == nil {
		http.NotFound(w, r)
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}

	blob, err := mediaRepo.GetCoverBlob(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "Cover konnte nicht geladen werden", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", http.DetectContentType(blob))
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(blob)
}

func (s *Server) handleStatusAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(s.scanner.Snapshot())
}

func (s *Server) handleMediaGameStateUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		http.Redirect(w, r, "/config", http.StatusSeeOther)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	target := safeReturnTo(r, fmt.Sprintf("/media/%d", id))

	currentUser := currentUserFromContext(r.Context())
	gsRepo := s.currentGameStateRepo()
	_, mediaRepo, _ := s.currentState()
	if currentUser == nil || gsRepo == nil || mediaRepo == nil {
		setFlash(w, flashErrCookie, "Benutzerprofil oder Datenbank nicht verfügbar.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	if _, err := mediaRepo.GetByID(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		setFlash(w, flashErrCookie, fmt.Sprintf("Spiel konnte nicht geladen werden: %v", err))
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	if err := r.ParseForm(); err != nil {
		setFlash(w, flashErrCookie, "Ungültige Formulardaten.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	dev := normalizeDeviceID(r.FormValue("device_id"))
	if strings.TrimSpace(r.FormValue("device_id")) == "" {
		dev = resolveClientDeviceID(r)
	}
	installState, ok := model.NormalizeGameInstallState(r.FormValue("install_state"))
	if !ok {
		setFlash(w, flashErrCookie, "Ungültiger Installationsstatus.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	st := model.ClientGameState{
		UserID:       currentUser.ID,
		DeviceID:     dev,
		MediaItemID:  id,
		InstallState: installState,
		InstallPath:  strings.TrimSpace(r.FormValue("install_path")),
		LaunchPath:   strings.TrimSpace(r.FormValue("launch_path")),
	}
	if err := gsRepo.Upsert(r.Context(), st); err != nil {
		setFlash(w, flashErrCookie, fmt.Sprintf("Status konnte nicht gespeichert werden: %v", err))
	} else if installState == model.GameInstalled {
		setFlash(w, flashOKCookie, fmt.Sprintf("Als installiert auf '%s' gespeichert.", formatDeviceLabel(dev)))
	} else {
		setFlash(w, flashOKCookie, fmt.Sprintf("Auf '%s' als nicht installiert markiert.", formatDeviceLabel(dev)))
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *Server) handleClientDeviceSwitch(w http.ResponseWriter, r *http.Request) {
	target := safeReturnTo(r, "/")
	if err := r.ParseForm(); err != nil {
		setFlash(w, flashErrCookie, "Ungültige Formulardaten.")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	raw := strings.TrimSpace(r.FormValue("device_id"))
	if custom := strings.TrimSpace(r.FormValue("custom_device_id")); custom != "" {
		raw = custom
	}
	dev := normalizeDeviceID(raw)
	setClientDeviceCookie(w, dev)
	setFlash(w, flashOKCookie, fmt.Sprintf("Aktives Client-Gerät: %s", formatDeviceLabel(dev)))
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":    false,
		"error": msg,
	})
}

func (s *Server) handleAPIClientGameState(w http.ResponseWriter, r *http.Request) {
	if !s.isReady() {
		writeJSONError(w, http.StatusServiceUnavailable, "Server ist noch nicht konfiguriert")
		return
	}
	var payload struct {
		MediaItemID  int64  `json:"media_item_id"`
		UserID       int64  `json:"user_id"`
		DeviceID     string `json:"device_id"`
		InstallState string `json:"install_state"`
		InstallPath  string `json:"install_path"`
		LaunchPath   string `json:"launch_path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Ungültiges JSON-Format")
		return
	}
	if payload.MediaItemID <= 0 {
		writeJSONError(w, http.StatusBadRequest, "media_item_id muss > 0 sein")
		return
	}

	_, mediaRepo, _ := s.currentState()
	userRepo := s.currentUserRepo()
	gsRepo := s.currentGameStateRepo()
	if mediaRepo == nil || userRepo == nil || gsRepo == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Datenbank nicht verfügbar")
		return
	}

	if _, err := mediaRepo.GetByID(r.Context(), payload.MediaItemID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSONError(w, http.StatusNotFound, "Medien-Eintrag nicht gefunden")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var targetUserID int64
	if payload.UserID > 0 {
		u, err := userRepo.GetByID(r.Context(), payload.UserID)
		if err != nil || u == nil {
			writeJSONError(w, http.StatusNotFound, "Benutzer-ID nicht gefunden")
			return
		}
		targetUserID = u.ID
	} else if u := currentUserFromContext(r.Context()); u != nil {
		targetUserID = u.ID
	} else {
		writeJSONError(w, http.StatusBadRequest, "user_id konnte nicht aufgelöst werden")
		return
	}

	installState, ok := model.NormalizeGameInstallState(payload.InstallState)
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "install_state muss 'installed' oder 'not_installed' sein")
		return
	}

	dev := normalizeDeviceID(payload.DeviceID)
	st := model.ClientGameState{
		UserID:       targetUserID,
		DeviceID:     dev,
		MediaItemID:  payload.MediaItemID,
		InstallState: installState,
		InstallPath:  strings.TrimSpace(payload.InstallPath),
		LaunchPath:   strings.TrimSpace(payload.LaunchPath),
	}
	if err := gsRepo.Upsert(r.Context(), st); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	saved, err := gsRepo.Get(r.Context(), targetUserID, dev, payload.MediaItemID)
	if err != nil {
		saved = &st
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":    true,
		"state": saved,
	})
}

func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	s.scanner.CancelScan()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprint(w, `<!DOCTYPE html><html lang="de"><head><meta charset="UTF-8"><title>Beendet</title></head><body style="background:#121417;color:#e4e6eb;font-family:sans-serif;padding:2rem;">
		<h2>Programm beendet</h2>
		<p>Der lokale Server wurde heruntergefahren. Du kannst diesen Tab jetzt schließen.</p>
	</body></html>`)

	select {
	case s.shutdownChan <- struct{}{}:
	default:
	}
}
