package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"anime-indexer/internal/config"
	"anime-indexer/internal/db"
	"anime-indexer/internal/model"
	"anime-indexer/internal/provider"
	"anime-indexer/internal/scanner"
)

//go:embed templates/*.html static/*
var embeddedAssets embed.FS

// ServerOptions configures optional runtime modes for the web server.
type ServerOptions struct {
	MultiUser bool
	OSUser    string
}

// Server bundles HTTP routing, embedded templates, configuration state, DB repositories, and scan orchestration.
type Server struct {
	configPath    string
	multiUser     bool
	mu            sync.RWMutex
	cfg           config.Config
	mediaRepo     *db.MediaRepository
	libRepo       *db.LibraryRepository
	userRepo      *db.UserRepository
	gameStateRepo *db.GameStateRepository
	registry      *provider.Registry
	userResolver UserResolver
	scanner      *scanner.Service
	templates    map[string]*template.Template
	shutdownChan chan struct{}
}

// NewServer creates a Server with parsed templates and embedded static assets.
func NewServer(
	configPath string,
	cfg config.Config,
	mediaRepo *db.MediaRepository,
	libRepo *db.LibraryRepository,
	registry *provider.Registry,
	scanSvc *scanner.Service,
	opts ServerOptions,
) (*Server, error) {
	funcMap := template.FuncMap{
		"paragraphs": func(s string) []string {
			var out []string
			for _, line := range strings.Split(s, "\n") {
				if trimmed := strings.TrimSpace(line); trimmed != "" {
					out = append(out, trimmed)
				}
			}
			return out
		},
		"formatStatus": func(s string) string {
			switch strings.ToUpper(strings.TrimSpace(s)) {
			case "FINISHED":
				return "Abgeschlossen"
			case "RELEASING":
				return "Laufend"
			case "NOT_YET_RELEASED":
				return "Angekündigt"
			case "CANCELLED":
				return "Abgebrochen"
			case "HIATUS":
				return "Pausiert"
			case "":
				return "Unbekannt"
			default:
				return s
			}
		},
		"formatWatchStatus": func(s model.WatchStatus) string {
			switch s {
			case model.WatchWatching:
				return "Am Schauen"
			case model.WatchCompleted:
				return "Gesehen"
			case model.WatchPlanToWatch:
				return "Geplant"
			case model.WatchDropped:
				return "Abgebrochen"
			default:
				return "Ungesehen"
			}
		},
		"mediaTypeLabel": func(t model.MediaType) string {
			return model.MediaTypeLabel(t)
		},
		"toJSON": func(v any) string {
			b, err := json.Marshal(v)
			if err != nil {
				return "[]"
			}
			return string(b)
		},
	}

	pages := []string{"library", "detail", "manage", "libraries", "config", "scan", "profiles"}
	templates := make(map[string]*template.Template, len(pages))

	for _, page := range pages {
		tmpl, err := template.New("layout.html").Funcs(funcMap).ParseFS(
			embeddedAssets,
			"templates/layout.html",
			"templates/"+page+".html",
		)
		if err != nil {
			return nil, fmt.Errorf("Template '%s' konnte nicht geladen werden: %w", page, err)
		}
		templates[page] = tmpl
	}

	var (
		userRepo      *db.UserRepository
		gameStateRepo *db.GameStateRepository
	)
	if mediaRepo != nil && mediaRepo.DB() != nil {
		userRepo = db.NewUserRepository(mediaRepo.DB())
		gameStateRepo = db.NewGameStateRepository(mediaRepo.DB())
	}

	srv := &Server{
		configPath:    configPath,
		multiUser:     opts.MultiUser,
		cfg:           cfg,
		mediaRepo:     mediaRepo,
		libRepo:       libRepo,
		userRepo:      userRepo,
		gameStateRepo: gameStateRepo,
		registry:      registry,
		scanner:      scanSvc,
		templates:    templates,
		shutdownChan: make(chan struct{}, 1),
	}

	osName := strings.TrimSpace(opts.OSUser)
	displayName := osName
	if osName == "" {
		osName = DetectOSUsername()
		displayName = DetectOSDisplayName()
	}
	osResolver := NewOSUserResolver(srv.currentUserRepo, osName, displayName)
	if opts.MultiUser {
		srv.userResolver = NewMultiUserCookieResolver(srv.currentUserRepo, osResolver)
	} else {
		srv.userResolver = osResolver
	}

	return srv, nil
}

// ConfigSnapshot returns the currently active Config thread-safely.
func (s *Server) ConfigSnapshot() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// ShutdownChan signals when the user triggers shutdown via POST /quit.
func (s *Server) ShutdownChan() <-chan struct{} {
	return s.shutdownChan
}

// Close closes the currently active database repository.
func (s *Server) Close() error {
	s.mu.Lock()
	repo := s.mediaRepo
	s.mediaRepo = nil
	s.libRepo = nil
	s.userRepo = nil
	s.gameStateRepo = nil
	s.mu.Unlock()
	if repo != nil {
		return repo.Close()
	}
	return nil
}

// Handler returns the configured http.Handler with all application routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	staticSub, _ := fs.Sub(embeddedAssets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticSub))))

	mux.HandleFunc("GET /{$}", s.handleLibrary)
	mux.HandleFunc("GET /media/{id}", s.handleMediaDetail)
	mux.HandleFunc("GET /media/{id}/files/{fileID}", s.handleMediaFile)
	mux.HandleFunc("GET /media/{id}/files/{fileID}/thumb", s.handleMediaFileThumb)
	mux.HandleFunc("GET /media/{id}/playlist.m3u", s.handleMediaPlaylist)
	mux.HandleFunc("POST /media/{id}/state", s.handleMediaStateUpdate)
	mux.HandleFunc("POST /media/{id}/game-state", s.handleMediaGameStateUpdate)
	mux.HandleFunc("POST /media/{id}/scan-files", s.handleMediaScanFiles)
	mux.HandleFunc("POST /media/{id}/generate-cover", s.handleMediaGenerateCover)
	mux.HandleFunc("POST /media/{id}/generate-thumbs", s.handleMediaGenerateThumbs)
	mux.HandleFunc("POST /media/{id}/refresh", s.handleMediaRefresh)
	mux.HandleFunc("POST /media/{id}/reassign", s.handleMediaReassign)
	mux.HandleFunc("POST /media/{id}/delete", s.handleMediaDelete)

	mux.HandleFunc("GET /manage", s.handleManage)
	mux.HandleFunc("POST /manage/resolve-folder", s.handleFolderResolve)
	mux.HandleFunc("POST /manage/resolve-local", s.handleManageResolveLocal)
	mux.HandleFunc("POST /manage/prune-missing", s.handlePruneMissing)

	mux.HandleFunc("GET /libraries", s.handleLibrariesPage)
	mux.HandleFunc("POST /libraries", s.handleLibraryCreate)
	mux.HandleFunc("POST /libraries/{id}/update", s.handleLibraryUpdate)
	mux.HandleFunc("POST /libraries/{id}/delete", s.handleLibraryDelete)

	mux.HandleFunc("GET /config", s.handleConfigForm)
	mux.HandleFunc("POST /config", s.handleConfigSave)

	mux.HandleFunc("GET /scan", s.handleScanPage)
	mux.HandleFunc("POST /scan/start", s.handleScanStart)
	mux.HandleFunc("POST /scan/cancel", s.handleScanCancel)
	mux.HandleFunc("POST /scan/select", s.handleScanSelect)
	mux.HandleFunc("POST /scan/resolve-batch", s.handleScanResolveBatch)
	mux.HandleFunc("POST /scan/resolve-local", s.handleScanResolveLocal)
	mux.HandleFunc("POST /scan/finish", s.handleScanFinish)
	mux.HandleFunc("POST /scan/backfill-meta", s.handleBackfillMeta)
	mux.HandleFunc("POST /scan/files", s.handleScanFiles)

	mux.HandleFunc("GET /profiles", s.handleProfilesPage)
	mux.HandleFunc("POST /profiles", s.handleProfileCreate)
	mux.HandleFunc("POST /profiles/switch", s.handleProfileSwitch)
	mux.HandleFunc("POST /client/device", s.handleClientDeviceSwitch)

	mux.HandleFunc("GET /covers/{id}", s.handleCover)
	mux.HandleFunc("GET /api/status", s.handleStatusAPI)
	mux.HandleFunc("POST /api/client/game-state", s.handleAPIClientGameState)
	mux.HandleFunc("POST /quit", s.handleQuit)

	return s.withUserMiddleware(mux)
}

func (s *Server) currentGameStateRepo() *db.GameStateRepository {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gameStateRepo
}

func (s *Server) currentUserRepo() *db.UserRepository {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.userRepo
}

func (s *Server) currentState() (config.Config, *db.MediaRepository, *db.LibraryRepository) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg, s.mediaRepo, s.libRepo
}

func (s *Server) isReady() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.IsConfigured() && s.mediaRepo != nil && s.libRepo != nil
}

func (s *Server) swapConfigAndRepos(newCfg config.Config, newMediaRepo *db.MediaRepository, newLibRepo *db.LibraryRepository) error {
	s.mu.Lock()
	oldRepo := s.mediaRepo
	if err := s.scanner.Configure(newMediaRepo, newLibRepo); err != nil {
		s.mu.Unlock()
		return err
	}
	s.cfg = newCfg
	s.mediaRepo = newMediaRepo
	s.libRepo = newLibRepo
	if newMediaRepo != nil && newMediaRepo.DB() != nil {
		s.userRepo = db.NewUserRepository(newMediaRepo.DB())
		s.gameStateRepo = db.NewGameStateRepository(newMediaRepo.DB())
	} else {
		s.userRepo = nil
		s.gameStateRepo = nil
	}
	s.mu.Unlock()

	if oldRepo != nil && oldRepo != newMediaRepo {
		_ = oldRepo.Close()
	}
	return nil
}

type baseViewData struct {
	Title             string
	ActiveNav         string
	ScanPhase         model.ScanPhase
	IsConfigured      bool
	CurrentUser       *model.User
	MultiUser         bool
	AllUsers          []model.User
	ActiveDeviceID    string
	ActiveDeviceLabel string
	FlashOK           string
	FlashErr          string
}

func (s *Server) newBaseViewData(r *http.Request, title, activeNav string) baseViewData {
	snap := s.scanner.Snapshot()
	deviceID := resolveClientDeviceID(r)
	data := baseViewData{
		Title:             title,
		ActiveNav:         activeNav,
		ScanPhase:         snap.Phase,
		IsConfigured:      s.isReady(),
		CurrentUser:       currentUserFromContext(r.Context()),
		MultiUser:         s.multiUser,
		ActiveDeviceID:    deviceID,
		ActiveDeviceLabel: formatDeviceLabel(deviceID),
	}
	if s.multiUser {
		if userRepo := s.currentUserRepo(); userRepo != nil {
			if users, err := userRepo.ListAll(r.Context()); err == nil {
				data.AllUsers = users
			}
		}
	}
	return data
}

func (s *Server) renderPage(w http.ResponseWriter, r *http.Request, pageName string, data any) {
	tmpl, ok := s.templates[pageName]
	if !ok {
		http.Error(w, "Template nicht gefunden", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	if err := tmpl.Execute(w, data); err != nil {
		http.Error(w, "Template-Fehler: "+err.Error(), http.StatusInternalServerError)
	}
}

const (
	flashOKCookie  = "ai_flash_ok"
	flashErrCookie = "ai_flash_err"
)

func setFlash(w http.ResponseWriter, cookieName, msg string) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    url.QueryEscape(msg),
		Path:     "/",
		MaxAge:   30,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func popFlash(w http.ResponseWriter, r *http.Request) (okMsg, errMsg string) {
	if c, err := r.Cookie(flashOKCookie); err == nil {
		okMsg, _ = url.QueryUnescape(c.Value)
		http.SetCookie(w, &http.Cookie{Name: flashOKCookie, Path: "/", MaxAge: -1, HttpOnly: true})
	}
	if c, err := r.Cookie(flashErrCookie); err == nil {
		errMsg, _ = url.QueryUnescape(c.Value)
		http.SetCookie(w, &http.Cookie{Name: flashErrCookie, Path: "/", MaxAge: -1, HttpOnly: true})
	}
	return okMsg, errMsg
}
