package web

import (
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"

	"anime-indexer/internal/config"
	"anime-indexer/internal/model"
)

func TestValidateCustomURL(t *testing.T) {
	for _, raw := range []string{"trp://open_folder?path=abc", "  vlc://play?url=http://nas/1.m3u ", "http://localhost:8080/run"} {
		if u, ok := ValidateCustomURL(raw); !ok || u == "" {
			t.Errorf("expected ValidateCustomURL(%q) to succeed", raw)
		}
	}
	for _, raw := range []string{"", "javascript://alert(1)", "javascript:alert(1)", "data://text/plain,hi", "vbscript://msgbox", "/relative/path", "no-scheme"} {
		if _, ok := ValidateCustomURL(raw); ok {
			t.Errorf("expected ValidateCustomURL(%q) to fail", raw)
		}
	}
}

func TestBuildItemAndFileActionsWithPathMapping(t *testing.T) {
	cfg := config.Config{PublicBaseURL: "http://nas01:8765/"}
	lib := model.Library{
		ID:             1,
		Name:           "Animes",
		MediaType:      model.MediaTypeAnime,
		RootPath:       "/mnt/animes",
		ClientRootPath: `\\nas01\Archiv\Animes`,
		CustomActions: []model.CustomAction{
			{Label: "Ordner öffnen", Scope: model.ActionScopeItem, Template: "trp://open_folder?path={{folder_path_url}}&id={{item_id}}"},
			{Label: "Playlist starten", Scope: model.ActionScopeItem, Template: "trp://play_playlist?url={{playlist_url_url}}"},
			{Label: "Abspielen", Scope: model.ActionScopeFile, Template: "trp://play_file?file={{file_path_url}}&b64={{file_path_b64}}&ep={{sort_index}}"},
			{Label: "Unsicher", Scope: model.ActionScopeItem, Template: "javascript://evil"},
		},
	}

	item := &model.MediaItem{
		ID:           7,
		LibraryID:    1,
		MediaType:    model.MediaTypeAnime,
		FolderName:   "Frieren S01",
		FolderPath:   "/mnt/animes/Frieren S01",
		ExternalID:   "154587",
		TitleEnglish: "Frieren: Beyond Journey's End",
	}

	req := httptest.NewRequest("GET", "http://localhost:8765/media/7", nil)
	baseURL := ResolvePublicBaseURL(cfg, "", req)
	if baseURL != "http://nas01:8765" {
		t.Fatalf("unexpected baseURL: %q", baseURL)
	}

	noFileActions := BuildItemActions(lib, baseURL, item, false)
	if len(noFileActions) != 1 || noFileActions[0].Label != "Ordner öffnen" {
		t.Fatalf("expected only folder action when hasFiles=false, got %+v", noFileActions)
	}
	if !strings.Contains(string(noFileActions[0].URL), "trp://open_folder?path=%5C%5Cnas01%5CArchiv%5CAnimes%5CFrieren%20S01&id=7") {
		t.Fatalf("unexpected folder action URL: %q", noFileActions[0].URL)
	}

	withFileActions := BuildItemActions(lib, baseURL, item, true)
	if len(withFileActions) != 2 {
		t.Fatalf("expected 2 item actions, got %+v", withFileActions)
	}
	if string(withFileActions[1].URL) != "trp://play_playlist?url=http%3A%2F%2Fnas01%3A8765%2Fmedia%2F7%2Fplaylist.m3u" {
		t.Fatalf("unexpected playlist action URL: %q", withFileActions[1].URL)
	}

	f := model.MediaFile{
		ID:           11,
		MediaItemID:  7,
		FileKind:     "video",
		FileName:     "Frieren - 01.mkv",
		RelativePath: "Season1/Frieren - 01.mkv",
		FilePath:     "/mnt/animes/Frieren S01/Season1/Frieren - 01.mkv",
		SortIndex:    1,
	}
	fileActions := BuildFileActions(lib, baseURL, item, f)
	if len(fileActions) != 1 {
		t.Fatalf("expected 1 file action, got %+v", fileActions)
	}
	wantMapped := `\\nas01\Archiv\Animes\Frieren S01\Season1\Frieren - 01.mkv`
	wantB64 := base64.URLEncoding.EncodeToString([]byte(wantMapped))
	if !strings.Contains(string(fileActions[0].URL), "b64="+wantB64) || !strings.Contains(string(fileActions[0].URL), "&ep=1") {
		t.Fatalf("unexpected file action URL: %q", fileActions[0].URL)
	}
}

func TestBuildGameInstallAndLaunchActions(t *testing.T) {
	lib := model.Library{
		ID:             9,
		Name:           "Spiele",
		MediaType:      model.MediaTypeGame,
		ClientRootPath: `\\nas01\Games`,
		CustomActions: []model.CustomAction{
			{Label: "Spiel installieren", Scope: model.ActionScopeGameInstall, Template: "trp://install_game?src={{folder_path_url}}&device={{device_id_url}}&cb={{callback_url_url}}"},
			{Label: "Spiel starten", Scope: model.ActionScopeGameLaunch, Template: "trp://launch_game?exe={{launch_path_url}}&dir={{install_path_url}}"},
		},
	}
	item := &model.MediaItem{
		ID:         42,
		LibraryID:  9,
		MediaType:  model.MediaTypeGame,
		FolderName: "Hades",
		Title:      "Hades",
	}

	ctxUninstalled := GameActionContext{UserID: 1, DeviceID: "Gaming-PC"}
	instActions := BuildGameInstallActions(lib, "http://nas01:8765", item, ctxUninstalled)
	if len(instActions) != 1 || !strings.Contains(string(instActions[0].URL), "device=Gaming-PC") || !strings.Contains(string(instActions[0].URL), "cb=http%3A%2F%2Fnas01%3A8765%2Fapi%2Fclient%2Fgame-state") {
		t.Fatalf("unexpected game install actions: %+v", instActions)
	}
	if emptyLaunch := BuildGameLaunchActions(lib, "http://nas01:8765", item, ctxUninstalled); len(emptyLaunch) != 0 {
		t.Fatalf("expected launch actions suppressed when launch_path empty, got %+v", emptyLaunch)
	}

	ctxInstalled := GameActionContext{
		UserID:   1,
		DeviceID: "Gaming-PC",
		State: &model.ClientGameState{
			InstallState: model.GameInstalled,
			InstallPath:  `D:\Games\Hades`,
			LaunchPath:   `D:\Games\Hades\Hades.exe`,
		},
	}
	launchActions := BuildGameLaunchActions(lib, "http://nas01:8765", item, ctxInstalled)
	if len(launchActions) != 1 || !strings.Contains(string(launchActions[0].URL), "exe=D%3A%5CGames%5CHades%5CHades.exe") {
		t.Fatalf("unexpected game launch actions: %+v", launchActions)
	}
}
