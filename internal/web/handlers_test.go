package web

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"media-indexer/internal/config"
	"media-indexer/internal/db"
	"media-indexer/internal/model"
	"media-indexer/internal/provider"
	"media-indexer/internal/scanner"
	"media-indexer/internal/thumbgen"
	"media-indexer/internal/tmdb"
)

type stubProvider struct{}

func (s *stubProvider) ID() string                          { return "anilist" }
func (s *stubProvider) DisplayName() string                 { return "AniList" }
func (s *stubProvider) SupportedTypes() []model.MediaType   { return []model.MediaType{model.MediaTypeAnime} }
func (s *stubProvider) SupportsOnlineSearch() bool          { return true }
func (s *stubProvider) RequiresAPIKey() bool                { return false }
func (s *stubProvider) CleanSearchTerm(name string) string  { return name }
func (s *stubProvider) SearchWebURL(q string) string        { return "https://anilist.co/search/anime?search=" + url.QueryEscape(q) }
func (s *stubProvider) Search(_ context.Context, _ model.MediaType, _, _ string) ([]model.MetadataCandidate, error) {
	return nil, nil
}
func (s *stubProvider) FetchByExternalID(_ context.Context, _ model.MediaType, rawID, _ string) (*model.MediaMetadata, error) {
	if rawID == "42" || strings.Contains(rawID, "/42") {
		return &model.MediaMetadata{
			ExternalSource: "anilist",
			ExternalID:     "42",
			ExternalURL:    "https://anilist.co/anime/42",
			Title:          "Answer FortyTwo",
			TitleEnglish:   "Answer 42 English",
			UnitCount:      12,
			Score:          8.0,
			Year:           2024,
			Status:         "FINISHED",
			CoverURL:       "https://img/42.png",
			Extra:          map[string]any{"mal_id": 99},
		}, nil
	}
	return nil, errors.New("not found")
}
func (s *stubProvider) InspectLocalFolder(_ context.Context, _ model.MediaType, _ string) (*model.MediaMetadata, error) {
	return nil, nil
}
func (s *stubProvider) DownloadCover(_ context.Context, _ string) ([]byte, error) {
	return []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, nil
}

func newTestServerWithOpts(t *testing.T, configured bool, opts ServerOptions) (*Server, string, string) {
	t.Helper()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	animeDir := filepath.Join(tmp, "animes")
	if err := os.MkdirAll(filepath.Join(animeDir, "LocalNewShow"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(animeDir, "SyncedShow"), 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(tmp, "media_library.db")

	reg := provider.NewRegistry(
		&stubProvider{},
		provider.NewTMDBProvider(tmdb.NewClient()),
		provider.NewLocalVideoProvider(),
		provider.NewLocalGalleryProvider(),
		provider.NewLocalGameProvider(),
	)
	var cfg config.Config
	var mediaRepo *db.MediaRepository
	var libRepo *db.LibraryRepository
	if configured {
		cfg = config.Config{DBPath: dbPath}
		sqlDB, err := db.Open(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sqlDB.Close() })
		mediaRepo = db.NewMediaRepository(sqlDB)
		libRepo = db.NewLibraryRepository(sqlDB)

		lib, err := libRepo.Create(context.Background(), model.Library{
			Name:      "Animes",
			MediaType: model.MediaTypeAnime,
			Provider:  "anilist",
			RootPath:  animeDir,
		})
		if err != nil {
			t.Fatal(err)
		}

		absSynced, _ := filepath.Abs(filepath.Join(animeDir, "SyncedShow"))
		if err := mediaRepo.Upsert(context.Background(), &model.MediaItem{
			LibraryID:      lib.ID,
			MediaType:      model.MediaTypeAnime,
			FolderName:     "SyncedShow",
			FolderPath:     absSynced,
			ExternalSource: "anilist",
			ExternalID:     "42",
			ExternalURL:    "https://anilist.co/anime/42",
			Title:          "Synced Romaji",
			TitleEnglish:   "Synced English",
			TitleNative:    "同期テスト",
			Description:    "First paragraph.\nSecond paragraph.",
			UnitCount:      12,
			Score:          8.4,
			Year:           2024,
			Status:         "FINISHED",
			Extra:          map[string]any{"mal_id": 99},
			MetaItems: []model.MetaItem{
				{Type: model.MetaTypeGenre, Name: "Action", Hidden: false},
				{Type: model.MetaTypeTag, Name: "Isekai", Hidden: false},
				{Type: model.MetaTypeTag, Name: "HiddenPlotSpoiler", Hidden: true},
			},
		}, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}); err != nil {
			t.Fatal(err)
		}
		if err := mediaRepo.Upsert(context.Background(), &model.MediaItem{
			LibraryID:  lib.ID,
			MediaType:  model.MediaTypeAnime,
			FolderName: "NeedsMetaShow",
			FolderPath: filepath.Join(animeDir, "NeedsMetaShow"),
			ExternalID: "42",
			Title:      "Needs Meta",
		}, nil); err != nil {
			t.Fatal(err)
		}
	}

	if opts.OSUser == "" {
		opts.OSUser = "testosuser"
	}

	var srv *Server
	svc := scanner.NewService(reg, mediaRepo, libRepo, func() config.Config {
		if srv != nil {
			return srv.ConfigSnapshot()
		}
		return cfg
	})
	svc.SetRequestDelay(0)

	var err error
	srv, err = NewServer(cfgPath, cfg, mediaRepo, libRepo, reg, svc, opts)
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, animeDir, dbPath
}

func TestUnconfiguredRedirectsToConfigAndCreatesLibrary(t *testing.T) {
	srv, animeDir, dbPath := newTestServerWithOpts(t, false, ServerOptions{OSUser: "testosuser"})
	h := srv.Handler()

	// Unconfigured GET / redirects to /config
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/config" {
		t.Fatalf("expected redirect to /config, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// POST /config saves db_path and redirects to /libraries when 0 libraries exist
	form := url.Values{"db_path": {dbPath}}
	req := httptest.NewRequest(http.MethodPost, "/config", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/libraries" {
		t.Fatalf("expected redirect to /libraries after /config save, got %d %q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}

	// POST /libraries creates first library
	libForm := url.Values{
		"name":       {"Animes"},
		"media_type": {"anime"},
		"provider":   {"anilist"},
		"root_path":  {animeDir},
	}
	req = httptest.NewRequest(http.MethodPost, "/libraries", strings.NewReader(libForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/libraries" {
		t.Fatalf("expected redirect to /libraries after create, got %d", rec.Code)
	}

	// Subsequent GET / renders library dashboard and GET /manage renders folder comparison
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Medienbibliothek") {
		t.Fatalf("expected media library dashboard, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manage", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "LocalNewShow") {
		t.Fatalf("expected manage view with LocalNewShow, got %d", rec.Code)
	}
}

func TestLibraryDetailManageCoversAndActions(t *testing.T) {
	srv, _, _ := newTestServerWithOpts(t, true, ServerOptions{OSUser: "testosuser"})
	h := srv.Handler()

	// GET / renders media library with English title, visible tags, no hidden spoiler tag
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", rec.Code)
	}
	libBody := rec.Body.String()
	if !strings.Contains(libBody, "Synced English") || !strings.Contains(libBody, `href="/media/1"`) || !strings.Contains(libBody, `/covers/1`) {
		t.Fatalf("library missing expected poster card content")
	}
	if !strings.Contains(libBody, `data-tag="Action"`) || !strings.Contains(libBody, `data-tag="Isekai"`) {
		t.Fatalf("library missing visible tag filter chips")
	}
	if strings.Contains(libBody, "HiddenPlotSpoiler") {
		t.Fatalf("hidden spoiler tag leaked into library page")
	}

	// GET /?tag=Isekai passes InitialTag
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?tag=Isekai", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `const initialTag = "Isekai"`) {
		t.Fatalf("expected InitialTag in library page")
	}

	// GET /media/1 renders detail page with metadata, synopsis, tags, and edit-mode link
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /media/1 status = %d", rec.Code)
	}
	detailBody := rec.Body.String()
	for _, expected := range []string{
		"Synced English",
		"Synced Romaji",
		"First paragraph.",
		"Second paragraph.",
		"https://anilist.co/anime/42",
		"https://myanimelist.net/anime/99",
		"/manage?lib=1&amp;q=SyncedShow",
		"/?lib=1&amp;tag=Action",
		"/?lib=1&amp;tag=Isekai",
		"Spoiler-Tags anzeigen (1)",
	} {
		if !strings.Contains(detailBody, expected) {
			t.Errorf("detail page missing %q", expected)
		}
	}

	// GET /media/999 returns 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/999", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown media detail, got %d", rec.Code)
	}

	// GET /manage?lib=1&q=SyncedShow renders management table + backfill button
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manage?lib=1&q=SyncedShow", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /manage status = %d", rec.Code)
	}
	manageBody := rec.Body.String()
	if !strings.Contains(manageBody, "LocalNewShow") || !strings.Contains(manageBody, `value="SyncedShow"`) || !strings.Contains(manageBody, "Fehlende Tags nachladen (1)") {
		t.Fatalf("manage view missing expected entries, query, or backfill button")
	}

	// POST /scan/backfill-meta redirects to /scan
	form := url.Values{"library_id": {"1"}}
	req := httptest.NewRequest(http.MethodPost, "/scan/backfill-meta", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/scan" {
		t.Fatalf("expected redirect to /scan from backfill-meta, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// GET /covers/1 serves PNG bytes, 404 for unknown
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/covers/1", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("unexpected cover response: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/covers/999", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown cover, got %d", rec.Code)
	}

	// POST /manage/resolve-folder rejects unsafe return_to and redirects safely
	form = url.Values{
		"library_id":     {"1"},
		"folder_name":    {"LocalNewShow"},
		"external_input": {"https://anilist.co/anime/42/answer"},
		"return_to":      {"//evil.example.com"},
	}
	req = httptest.NewRequest(http.MethodPost, "/manage/resolve-folder", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/manage?lib=1" {
		t.Fatalf("expected safe redirect to /manage?lib=1, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// GET /api/status returns valid JSON
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status failed: %d", rec.Code)
	}
	var snap model.ScanSnapshot
	if err := json.NewDecoder(rec.Body).Decode(&snap); err != nil {
		t.Fatalf("invalid status JSON: %v", err)
	}

	// POST /media/1/refresh, reassign, delete
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/media/1/refresh", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/manage" {
		t.Fatalf("expected redirect to /manage from refresh, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	reassignForm := url.Values{"external_input": {"42"}, "return_to": {"/manage?lib=1"}}
	req = httptest.NewRequest(http.MethodPost, "/media/1/reassign", strings.NewReader(reassignForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/manage?lib=1" {
		t.Fatalf("expected redirect to /manage?lib=1 from reassign, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/media/1/delete", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/manage" {
		t.Fatalf("expected redirect to /manage from delete, got %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestSingleUserWatchStateAndBlockedProfiles(t *testing.T) {
	srv, _, _ := newTestServerWithOpts(t, true, ServerOptions{MultiUser: false, OSUser: "localsteve"})
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "localsteve") || strings.Contains(body, `action="/profiles/switch"`) {
		t.Fatalf("expected OS user badge without switcher in single-user mode")
	}

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/profiles"},
		{http.MethodPost, "/profiles"},
		{http.MethodPost, "/profiles/switch"},
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s in single-user mode = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}

	form := url.Values{"action": {"inc_progress"}}
	req := httptest.NewRequest(http.MethodPost, "/media/1/state", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("inc_progress status = %d", rec.Code)
	}

	form = url.Values{"action": {"toggle_favorite"}}
	req = httptest.NewRequest(http.MethodPost, "/media/1/state", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("toggle_favorite status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/1", nil))
	detailBody := rec.Body.String()
	if !strings.Contains(detailBody, `value="1"`) || !strings.Contains(detailBody, "★ Favorit") {
		t.Fatalf("detail page did not reflect updated progress/favorite")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	libBody := rec.Body.String()
	if !strings.Contains(libBody, `data-watch-status="watching"`) || !strings.Contains(libBody, `data-favorite="1"`) {
		t.Fatalf("library did not reflect watching/favorite state")
	}
}

func TestMultiUserProfilesAndIsolation(t *testing.T) {
	srv, _, _ := newTestServerWithOpts(t, true, ServerOptions{MultiUser: true, OSUser: "localsteve"})
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/profiles", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "localsteve") {
		t.Fatalf("GET /profiles failed: %d", rec.Code)
	}

	form := url.Values{"action": {"save"}, "watch_status": {"completed"}, "progress_count": {"12"}}
	req := httptest.NewRequest(http.MethodPost, "/media/1/state", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save state failed: %d", rec.Code)
	}

	form = url.Values{"username": {"alice"}, "display_name": {"Alice"}}
	req = httptest.NewRequest(http.MethodPost, "/profiles", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /profiles failed: %d", rec.Code)
	}
	var aliceCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == activeUserCookie {
			aliceCookie = c
		}
	}
	if aliceCookie == nil || aliceCookie.Value == "" {
		t.Fatalf("expected %s cookie after profile creation", activeUserCookie)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(aliceCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	aliceBody := rec.Body.String()
	if !strings.Contains(aliceBody, `action="/profiles/switch"`) || !strings.Contains(aliceBody, "Alice") {
		t.Fatalf("expected profile switcher with Alice in multi-user mode")
	}
	if strings.Contains(aliceBody, `data-watch-status="completed"`) {
		t.Fatalf("expected Alice to have isolated unwatched state on Media 1")
	}

	form = url.Values{"user_id": {"1"}}
	req = httptest.NewRequest(http.MethodPost, "/profiles/switch", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /profiles/switch failed: %d", rec.Code)
	}
	var steveCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == activeUserCookie {
			steveCookie = c
		}
	}
	if steveCookie == nil || steveCookie.Value != "1" {
		t.Fatalf("expected cookie switched to user 1, got %+v", steveCookie)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(steveCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `data-watch-status="completed"`) {
		t.Fatalf("expected localsteve to still have completed state on Media 1")
	}
}

func TestFilesPlaylistAndCustomURLs(t *testing.T) {
	srv, animeDir, dbPath := newTestServerWithOpts(t, true, ServerOptions{OSUser: "localsteve"})
	h := srv.Handler()

	syncedDir := filepath.Join(animeDir, "SyncedShow")
	for _, fn := range []string{"SyncedShow - 01.mkv", "SyncedShow - 02.mkv"} {
		if err := os.WriteFile(filepath.Join(syncedDir, fn), []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Update Library 1 with ClientRootPath and CustomActions + set PublicBaseURL in /config
	cfgForm := url.Values{
		"db_path":         {dbPath},
		"public_base_url": {"http://nas01:8765"},
	}
	req := httptest.NewRequest(http.MethodPost, "/config", strings.NewReader(cfgForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /config failed: %d %s", rec.Code, rec.Body.String())
	}

	libForm := url.Values{
		"name":                  {"Animes"},
		"media_type":            {"anime"},
		"provider":              {"anilist"},
		"root_path":             {animeDir},
		"client_root_path":      {`\\nas01\Archiv\Animes`},
		"client_path_separator": {`\`},
		"action_label":          {"Ordner öffnen", "Playlist starten", "Episode starten"},
		"action_scope":          {"item", "item", "file"},
		"action_template": {
			"trp://open_folder?path={{folder_path_url}}",
			"trp://play_playlist?url={{playlist_url_url}}",
			"trp://play_file?file={{file_path_url}}&ep={{sort_index}}",
		},
	}
	req = httptest.NewRequest(http.MethodPost, "/libraries/1/update", strings.NewReader(libForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/libraries" {
		t.Fatalf("POST /libraries/1/update failed: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Scan files for Media 1
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/media/1/scan-files", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/media/1" {
		t.Fatalf("POST /media/1/scan-files failed: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Detail page renders files and trp:// hrefs without #ZgotmplZ
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /media/1 status = %d", rec.Code)
	}
	detailBody := rec.Body.String()
	if strings.Contains(detailBody, "#ZgotmplZ") {
		t.Fatalf("Go template blocked custom trp:// URL with #ZgotmplZ")
	}
	for _, want := range []string{
		"Dateien / Episoden (2)",
		"SyncedShow - 01.mkv",
		"SyncedShow - 02.mkv",
		`href="trp://open_folder?path=%5C%5Cnas01%5CArchiv%5CAnimes%5CSyncedShow"`,
		`href="trp://play_playlist?url=http%3A%2F%2Fnas01%3A8765%2Fmedia%2F1%2Fplaylist.m3u"`,
		`href="trp://play_file?file=%5C%5Cnas01%5CArchiv%5CAnimes%5CSyncedShow%5CSyncedShow%20-%2001.mkv&amp;ep=1"`,
	} {
		if !strings.Contains(detailBody, want) {
			t.Errorf("detail body missing %q", want)
		}
	}

	// GET /media/1/playlist.m3u returns #EXTM3U with client-mapped paths
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/1/playlist.m3u", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /media/1/playlist.m3u status = %d", rec.Code)
	}
	m3u := rec.Body.String()
	if !strings.HasPrefix(m3u, "#EXTM3U\n") || !strings.Contains(m3u, `\\nas01\Archiv\Animes\SyncedShow\SyncedShow - 01.mkv`) {
		t.Fatalf("unexpected playlist content:\n%s", m3u)
	}

	// POST /scan/files redirects to /scan
	form := url.Values{"library_id": {"1"}}
	req = httptest.NewRequest(http.MethodPost, "/scan/files", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/scan" {
		t.Fatalf("POST /scan/files redirect = %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func writeTinyPNG(t *testing.T, path string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGalleryLibraryDetailLightboxAndFileServing(t *testing.T) {
	srv, _, animeDir := newTestServerWithOpts(t, true, ServerOptions{})
	h := srv.Handler()

	galleryRoot := filepath.Join(filepath.Dir(animeDir), "galleries")
	albumDir := filepath.Join(galleryRoot, "Test Gallery")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	page1Bytes := writeTinyPNG(t, filepath.Join(albumDir, "01.png"))
	writeTinyPNG(t, filepath.Join(albumDir, "02.png"))
	if err := os.WriteFile(filepath.Join(albumDir, "meta.json"), []byte(`{
		"id": 777,
		"title": {"english": "My Test Gallery", "japanese": "テストギャラリー"},
		"num_pages": 2,
		"tags": [{"type": "tag", "name": "Artbook"}]
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create gallery library via POST /libraries
	form := url.Values{
		"name":       {"Galerien"},
		"media_type": {"gallery"},
		"provider":   {"local_gallery"},
		"root_path":  {galleryRoot},
	}
	req := httptest.NewRequest(http.MethodPost, "/libraries", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/libraries" {
		t.Fatalf("POST /libraries failed: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Start scan for library 2 (gallery)
	scanForm := url.Values{"library_id": {"2"}}
	req = httptest.NewRequest(http.MethodPost, "/scan/start", strings.NewReader(scanForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/scan" {
		t.Fatalf("POST /scan/start failed: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if srv.scanner.Snapshot().Phase == model.PhaseIdle {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Check dashboard for gallery library (?lib=2)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?lib=2", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /?lib=2 status = %d", rec.Code)
	}
	libHTML := rec.Body.String()
	if !strings.Contains(libHTML, "My Test Gallery") || !strings.Contains(libHTML, `data-tag="Artbook"`) {
		t.Fatalf("gallery dashboard missing title or tag chip")
	}

	// Look up created media item ID
	_, mediaRepo, _ := srv.currentState()
	item, err := mediaRepo.GetByFolderName(context.Background(), 2, "Test Gallery")
	if err != nil {
		t.Fatalf("GetByFolderName failed: %v", err)
	}
	files, err := mediaRepo.ListFilesByMediaID(context.Background(), item.ID)
	if err != nil || len(files) != 2 {
		t.Fatalf("expected 2 gallery files, got %d err=%v", len(files), err)
	}

	// Check detail page renders gallery grid, lightbox, and hides M3U playlist link
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/"+strconv.FormatInt(item.ID, 10), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /media/%d status = %d", item.ID, rec.Code)
	}
	detailHTML := rec.Body.String()
	for _, want := range []string{
		`id="galleryGrid"`,
		`id="galleryLightbox"`,
		`/media/` + strconv.FormatInt(item.ID, 10) + `/files/` + strconv.FormatInt(files[0].ID, 10),
		"Galerie-Seiten (2)",
		"+1 Seite",
	} {
		if !strings.Contains(detailHTML, want) {
			t.Errorf("gallery detail missing %q", want)
		}
	}
	if strings.Contains(detailHTML, "playlist.m3u") {
		t.Errorf("gallery detail should not render playlist.m3u link")
	}

	// Check manage view hides online search/reassign controls for local_gallery
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manage?lib=2", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /manage?lib=2 status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "Korrigieren") {
		t.Errorf("manage page for local_gallery should hide online reassign control")
	}

	// Serve image file 1 -> 200 + nosniff + exact PNG bytes
	fileURL := "/media/" + strconv.FormatInt(item.ID, 10) + "/files/" + strconv.FormatInt(files[0].ID, 10)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fileURL, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected file response headers: %d %+v", rec.Code, rec.Header())
	}
	if rec.Body.Len() != len(page1Bytes) {
		t.Fatalf("served file length = %d, want %d", rec.Body.Len(), len(page1Bytes))
	}

	// Cross-item file request -> 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/999/files/"+strconv.FormatInt(files[0].ID, 10), nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-item file access, got %d", rec.Code)
	}
}

func TestLocalVideoThumbnailsViewToggleAndSingleFileMovie(t *testing.T) {
	srv, _, animeDir := newTestServerWithOpts(t, true, ServerOptions{})
	h := srv.Handler()

	// 1. Local video library with Gronkh Skyrim S01E001 + thumbnail + S02E001 + folder cover
	videoRoot := filepath.Join(filepath.Dir(animeDir), "videos")
	lpDir := filepath.Join(videoRoot, "Gronkh - Skyrim")
	if err := os.MkdirAll(lpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lpDir, "Gronkh - Skyrim S01E001.mp4"), []byte("video1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lpDir, "Gronkh - Skyrim S02E001.mp4"), []byte("video2"), 0o644); err != nil {
		t.Fatal(err)
	}
	ep1ThumbBytes := writeTinyPNG(t, filepath.Join(lpDir, "Gronkh - Skyrim S01E001-thumb.png"))
	writeTinyPNG(t, filepath.Join(lpDir, "cover.png"))

	form := url.Values{
		"name":       {"Videos"},
		"media_type": {"video"},
		"provider":   {"local_video"},
		"root_path":  {videoRoot},
	}
	req := httptest.NewRequest(http.MethodPost, "/libraries", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/libraries" {
		t.Fatalf("POST /libraries (video) failed: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	scanForm := url.Values{"library_id": {"2"}}
	req = httptest.NewRequest(http.MethodPost, "/scan/start", strings.NewReader(scanForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /scan/start failed: %d", rec.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if srv.scanner.Snapshot().Phase == model.PhaseIdle {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	_, mediaRepo, _ := srv.currentState()
	lpItem, err := mediaRepo.GetByFolderName(context.Background(), 2, "Gronkh - Skyrim")
	if err != nil || !lpItem.HasCover {
		t.Fatalf("expected scanned LP item with cover: %+v err=%v", lpItem, err)
	}
	lpFiles, err := mediaRepo.ListFilesByMediaID(context.Background(), lpItem.ID)
	if err != nil || len(lpFiles) != 2 {
		t.Fatalf("expected 2 LP files, got %d err=%v", len(lpFiles), err)
	}

	// Detail page checks: S01E01, S02E01, view toggles, thumbnail <img>
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/"+strconv.FormatInt(lpItem.ID, 10), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /media/%d status = %d", lpItem.ID, rec.Code)
	}
	detailHTML := rec.Body.String()
	thumbURL := "/media/" + strconv.FormatInt(lpItem.ID, 10) + "/files/" + strconv.FormatInt(lpFiles[0].ID, 10) + "/thumb"
	for _, want := range []string{"S01E01", "S02E01", `id="viewListBtn"`, `id="viewGridBtn"`, thumbURL} {
		if !strings.Contains(detailHTML, want) {
			t.Errorf("video detail missing %q", want)
		}
	}

	// Serve episode 1 thumbnail -> 200 + nosniff
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, thumbURL, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Body.Len() != len(ep1ThumbBytes) {
		t.Fatalf("unexpected thumb response: %d len=%d nosniff=%q", rec.Code, rec.Body.Len(), rec.Header().Get("X-Content-Type-Options"))
	}
	// Cross-item thumb -> 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/999/files/"+strconv.FormatInt(lpFiles[0].ID, 10)+"/thumb", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-item thumb, got %d", rec.Code)
	}

	// 2. Single-file movie library with TMDB provider + missing API-key badge + local fallback adoption
	movieRoot := filepath.Join(filepath.Dir(animeDir), "movies")
	if err := os.MkdirAll(movieRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movieRoot, "Inception (2010).mkv"), []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTinyPNG(t, filepath.Join(movieRoot, "Inception (2010)-thumb.png"))

	movieLibForm := url.Values{
		"name":                  {"Filme"},
		"media_type":            {"movie"},
		"provider":              {"tmdb"},
		"root_path":             {movieRoot},
		"client_root_path":      {`\\nas01\Movies`},
		"client_path_separator": {`\`},
	}
	req = httptest.NewRequest(http.MethodPost, "/libraries", strings.NewReader(movieLibForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /libraries (movie) failed: %d", rec.Code)
	}

	// /libraries should warn about missing API key for TMDB library
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/libraries", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "API-Key fehlt") {
		t.Fatalf("expected missing TMDB API-key badge on /libraries")
	}

	// Adopt Inception (2010).mkv locally via POST /manage/resolve-local
	adoptForm := url.Values{
		"library_id":  {"3"},
		"folder_name": {"Inception (2010).mkv"},
		"return_to":   {"/manage?lib=3"},
	}
	req = httptest.NewRequest(http.MethodPost, "/manage/resolve-local", strings.NewReader(adoptForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/manage?lib=3" {
		t.Fatalf("POST /manage/resolve-local failed: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	movieItem, err := mediaRepo.GetByFolderName(context.Background(), 3, "Inception (2010).mkv")
	if err != nil || !movieItem.HasCover || movieItem.Title != "Inception (2010)" {
		t.Fatalf("unexpected locally adopted single movie item: %+v err=%v", movieItem, err)
	}

	// Playlist for single-file movie must map directly to \\nas01\Movies\Inception (2010).mkv without duplicating filename
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/"+strconv.FormatInt(movieItem.ID, 10)+"/playlist.m3u", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET single movie playlist status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `\\nas01\Movies\Inception (2010).mkv`) || strings.Contains(rec.Body.String(), `Inception (2010).mkv\Inception (2010).mkv`) {
		t.Fatalf("unexpected single movie playlist path:\n%s", rec.Body.String())
	}

	// Refreshing locally adopted item works without TMDB ExternalID
	refreshForm := url.Values{"return_to": {"/manage?lib=3"}}
	req = httptest.NewRequest(http.MethodPost, "/media/"+strconv.FormatInt(movieItem.ID, 10)+"/refresh", strings.NewReader(refreshForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST refresh on locally adopted movie failed: %d", rec.Code)
	}
}

func TestHelperFFmpegWeb(t *testing.T) {
	if os.Getenv("GO_WANT_WEB_FFMPEG") != "1" {
		return
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	_ = jpeg.Encode(os.Stdout, img, nil)
	os.Exit(0)
}

func TestFFmpegConfigCoverAndLazyEpisodeThumbnails(t *testing.T) {
	srv, _, animeDir := newTestServerWithOpts(t, true, ServerOptions{})
	h := srv.Handler()

	// Create dummy ffmpeg binary and attach helper generator
	tmpRoot := filepath.Dir(animeDir)
	fakeFFmpeg := filepath.Join(tmpRoot, "ffmpeg.exe")
	if err := os.WriteFile(fakeFFmpeg, []byte("exe"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv.scanner.SetThumbGenerator(thumbgen.NewGeneratorWithFactory(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestHelperFFmpegWeb")
		cmd.Env = append(os.Environ(), "GO_WANT_WEB_FFMPEG=1")
		return cmd
	}))

	// Save ffmpeg_path via POST /config
	cfgNow, _, _ := srv.currentState()
	cfgForm := url.Values{
		"db_path":     {cfgNow.DBPath},
		"ffmpeg_path": {fakeFFmpeg},
	}
	req := httptest.NewRequest(http.MethodPost, "/config", strings.NewReader(cfgForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /config with ffmpeg_path failed: %d", rec.Code)
	}

	// GET /config displays detected ffmpeg path
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Erkannt:") {
		t.Fatalf("GET /config missing Erkannt indicator")
	}

	// Create a video library with raw video file (NO cover.jpg, NO *-thumb.jpg)
	rawRoot := filepath.Join(tmpRoot, "raw_videos")
	rawFolder := filepath.Join(rawRoot, "My Clip")
	if err := os.MkdirAll(rawFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rawFolder, "Clip S01E01.mp4"), []byte("video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	libForm := url.Values{
		"name":       {"RawVideos"},
		"media_type": {"video"},
		"provider":   {"local_video"},
		"root_path":  {rawRoot},
	}
	req = httptest.NewRequest(http.MethodPost, "/libraries", strings.NewReader(libForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /libraries failed: %d", rec.Code)
	}

	scanForm := url.Values{"library_id": {"2"}}
	req = httptest.NewRequest(http.MethodPost, "/scan/start", strings.NewReader(scanForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /scan/start failed: %d", rec.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if srv.scanner.Snapshot().Phase == model.PhaseIdle {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	_, mediaRepo, _ := srv.currentState()
	item, err := mediaRepo.GetByFolderName(context.Background(), 2, "My Clip")
	if err != nil || !item.HasCover {
		t.Fatalf("expected scanned item with auto ffmpeg cover: %+v err=%v", item, err)
	}
	files, err := mediaRepo.ListFilesByMediaID(context.Background(), item.ID)
	if err != nil || len(files) != 1 || files[0].HasThumbnail() {
		t.Fatalf("expected 1 video file without eager disk thumbnail yet: %+v err=%v", files, err)
	}

	// Detail page renders generate-cover/generate-thumbs buttons & lazy thumb URL
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/"+strconv.FormatInt(item.ID, 10), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET detail status = %d", rec.Code)
	}
	detailHTML := rec.Body.String()
	thumbURL := "/media/" + strconv.FormatInt(item.ID, 10) + "/files/" + strconv.FormatInt(files[0].ID, 10) + "/thumb"
	for _, want := range []string{"Cover aus Video", "Thumbnails erzeugen", thumbURL} {
		if !strings.Contains(detailHTML, want) {
			t.Errorf("detail page missing %q", want)
		}
	}

	// Lazy GET /media/{id}/files/{fileID}/thumb generates cached JPEG, persists ThumbnailPath, leaves NAS folder untouched
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, thumbURL, nil))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("unexpected lazy thumb response: code=%d headers=%+v", rec.Code, rec.Header())
	}

	updatedFile, err := mediaRepo.GetFileByID(context.Background(), item.ID, files[0].ID)
	if err != nil || !updatedFile.HasThumbnail() {
		t.Fatalf("expected persisted thumbnail_path after lazy generation: %+v err=%v", updatedFile, err)
	}
	entries, err := os.ReadDir(rawFolder)
	if err != nil || len(entries) != 1 {
		t.Fatalf("source video dir was modified unexpectedly: %+v err=%v", entries, err)
	}

	// Manual POST /media/{id}/generate-cover succeeds and serves image/jpeg
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/media/"+strconv.FormatInt(item.ID, 10)+"/generate-cover", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST generate-cover status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/covers/"+strconv.FormatInt(item.ID, 10), nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("unexpected generated cover response: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestGameLibraryClientInstallLaunchStateAndCallbackAPI(t *testing.T) {
	srv, _, animeDir := newTestServerWithOpts(t, true, ServerOptions{})
	h := srv.Handler()

	gameRoot := filepath.Join(filepath.Dir(animeDir), "games")
	hadesDir := filepath.Join(gameRoot, "Hades")
	if err := os.MkdirAll(hadesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Hades.exe", "setup_hades.exe", "patch.7z"} {
		if err := os.WriteFile(filepath.Join(hadesDir, f), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeTinyPNG(t, filepath.Join(hadesDir, "cover.png"))

	libForm := url.Values{
		"name":                  {"Spiele"},
		"media_type":            {"game"},
		"provider":              {"local_game"},
		"root_path":             {gameRoot},
		"client_root_path":      {`\\nas01\Games`},
		"client_path_separator": {`\`},
		"action_label":          {"Spiel installieren", "Spiel starten"},
		"action_scope":          {"game_install", "game_launch"},
		"action_template": {
			"trp://install_game?path={{folder_path_url}}&device={{device_id_url}}&cb={{callback_url_url}}",
			"trp://launch_game?exe={{launch_path_url}}",
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/libraries", strings.NewReader(libForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /libraries (game) failed: %d", rec.Code)
	}

	scanForm := url.Values{"library_id": {"2"}}
	req = httptest.NewRequest(http.MethodPost, "/scan/start", strings.NewReader(scanForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /scan/start failed: %d", rec.Code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if srv.scanner.Snapshot().Phase == model.PhaseIdle {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	_, mediaRepo, _ := srv.currentState()
	gameItem, err := mediaRepo.GetByFolderName(context.Background(), 2, "Hades")
	if err != nil || !gameItem.HasCover {
		t.Fatalf("expected scanned game with cover: %+v err=%v", gameItem, err)
	}

	// Uninstalled state on default device -> shows Install action, hides Launch & playlist.m3u & Liste/Raster
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media/"+strconv.FormatInt(gameItem.ID, 10), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET game detail status = %d", rec.Code)
	}
	html := rec.Body.String()
	for _, want := range []string{"Nicht installiert", "trp://install_game?", "EXE", "Installer", "Archiv", "Ungespielt"} {
		if !strings.Contains(html, want) {
			t.Errorf("uninstalled game detail missing %q", want)
		}
	}
	for _, unwanted := range []string{"playlist.m3u", `id="viewListBtn"`, "trp://launch_game?"} {
		if strings.Contains(html, unwanted) {
			t.Errorf("uninstalled game detail should not contain %q", unwanted)
		}
	}

	// Switch active device to Gaming-PC via POST /client/device
	devForm := url.Values{"custom_device_id": {"Gaming-PC"}, "return_to": {"/"}}
	req = httptest.NewRequest(http.MethodPost, "/client/device", strings.NewReader(devForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /client/device failed: %d", rec.Code)
	}
	var pcCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == activeDeviceCookie {
			pcCookie = c
			break
		}
	}
	if pcCookie == nil || pcCookie.Value != "Gaming-PC" {
		t.Fatalf("expected Gaming-PC cookie, got %+v", pcCookie)
	}

	// Report installed state via JSON Callback API (simulating trp:// installer plugin)
	cbBody := `{"media_item_id":` + strconv.FormatInt(gameItem.ID, 10) + `,"device_id":"Gaming-PC","install_state":"installed","install_path":"D:\\Games\\Hades","launch_path":"D:\\Games\\Hades\\Hades.exe"}`
	req = httptest.NewRequest(http.MethodPost, "/api/client/game-state", strings.NewReader(cbBody))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("POST /api/client/game-state failed: %d %s", rec.Code, rec.Body.String())
	}

	// Detail page with Gaming-PC cookie now shows Installiert + Launch trp:// action
	req = httptest.NewRequest(http.MethodGet, "/media/"+strconv.FormatInt(gameItem.ID, 10), nil)
	req.AddCookie(pcCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET installed game detail failed: %d", rec.Code)
	}
	instHTML := rec.Body.String()
	if !strings.Contains(instHTML, `trp://launch_game?exe=D%3A%5CGames%5CHades%5CHades.exe`) || !strings.Contains(instHTML, `D:\Games\Hades`) {
		t.Fatalf("installed game detail missing launch action or paths")
	}

	// Dashboard with Gaming-PC cookie shows ✓ Installiert badge; Laptop cookie does NOT
	req = httptest.NewRequest(http.MethodGet, "/?lib=2", nil)
	req.AddCookie(pcCookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `class="poster-installed-badge"`) {
		t.Fatalf("dashboard with Gaming-PC cookie missing installed badge")
	}

	req = httptest.NewRequest(http.MethodGet, "/?lib=2", nil)
	req.AddCookie(&http.Cookie{Name: activeDeviceCookie, Value: "Laptop"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `class="poster-installed-badge"`) {
		t.Fatalf("dashboard with Laptop cookie should NOT show installed badge")
	}
}
