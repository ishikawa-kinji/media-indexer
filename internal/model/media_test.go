package model

import "testing"

func TestMediaItemDisplayTitle(t *testing.T) {
	tests := []struct {
		name string
		item MediaItem
		want string
	}{
		{
			name: "prefers english title",
			item: MediaItem{TitleEnglish: "Frieren: Beyond Journey's End", Title: "Sousou no Frieren", FolderName: "Frieren S01"},
			want: "Frieren: Beyond Journey's End",
		},
		{
			name: "falls back to title when english empty",
			item: MediaItem{TitleEnglish: "   ", Title: "Sousou no Frieren", FolderName: "Frieren S01"},
			want: "Sousou no Frieren",
		},
		{
			name: "falls back to folder name when titles empty",
			item: MediaItem{TitleEnglish: "", Title: " ", FolderName: "Frieren S01"},
			want: "Frieren S01",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.item.DisplayTitle(); got != tc.want {
				t.Errorf("DisplayTitle() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMediaItemMetaAndUserStateHelpers(t *testing.T) {
	m := MediaItem{
		Extra: map[string]any{"mal_id": float64(52991)},
		MetaItems: []MetaItem{
			{Type: MetaTypeGenre, Name: "Adventure", Hidden: false},
			{Type: MetaTypeTag, Name: "Isekai", Hidden: false},
			{Type: MetaTypeTag, Name: "Plot Twist", Hidden: true},
		},
	}
	if m.MALID() != 52991 {
		t.Fatalf("MALID() = %d, want 52991", m.MALID())
	}
	if len(m.VisibleMetaItems()) != 2 || len(m.HiddenMetaItems()) != 1 || len(m.VisibleMetaNames()) != 2 {
		t.Fatalf("unexpected meta item helpers: %+v", m.MetaItems)
	}
	if m.EffectiveWatchStatus() != WatchUnwatched || m.ProgressCount() != 0 || m.IsFavorite() {
		t.Fatalf("unexpected default user state on MediaItem")
	}

	m.UserState = &UserMediaState{
		WatchStatus:   WatchWatching,
		ProgressCount: 5,
		IsFavorite:    true,
	}
	if m.EffectiveWatchStatus() != WatchWatching || m.ProgressCount() != 5 || !m.IsFavorite() {
		t.Fatalf("unexpected populated user state: %+v", m.UserState)
	}
}

func TestLibraryPathMappingAndValidation(t *testing.T) {
	if !ValidMediaType("anime") || !ValidMediaType("video") || !ValidMediaType("gallery") || ValidMediaType("unknown") {
		t.Fatalf("unexpected ValidMediaType result")
	}
	if MediaTypeLabel(MediaTypeVideo) != "Videos" {
		t.Fatalf("expected MediaTypeLabel(video) = Videos, got %q", MediaTypeLabel(MediaTypeVideo))
	}
	if got := (MediaFile{SeasonNumber: 1, SortIndex: 1}).EpisodeCode(); got != "S01E01" {
		t.Fatalf("EpisodeCode() = %q, want S01E01", got)
	}
	if got := (MediaFile{SeasonNumber: 1, SortIndex: 120}).EpisodeCode(); got != "S01E120" {
		t.Fatalf("EpisodeCode() = %q, want S01E120", got)
	}
	if got := (MediaFile{SortIndex: 4}).EpisodeCode(); got != "#04" {
		t.Fatalf("EpisodeCode() = %q, want #04", got)
	}
	if got := (MediaFile{}).EpisodeCode(); got != "Datei" {
		t.Fatalf("EpisodeCode() = %q, want Datei", got)
	}
	if s, ok := NormalizeActionScope("game_install"); !ok || s != ActionScopeGameInstall {
		t.Fatalf("expected game_install scope, got %q %v", s, ok)
	}
	if s, ok := NormalizeActionScope("game_launch"); !ok || s != ActionScopeGameLaunch {
		t.Fatalf("expected game_launch scope, got %q %v", s, ok)
	}
	if st, ok := NormalizeGameInstallState("installed"); !ok || st != GameInstalled {
		t.Fatalf("expected installed, got %q %v", st, ok)
	}
	if _, ok := NormalizeGameInstallState("invalid"); ok {
		t.Fatal("expected invalid install state rejected")
	}
	gameItem := MediaItem{MediaType: MediaTypeGame, Extra: map[string]any{"game_origin": "store", "game_store": "steam"}}
	if gameItem.GameOrigin() != GameOriginStore || gameItem.GameStoreName() != "steam" {
		t.Fatalf("unexpected game origin/store: %q %q", gameItem.GameOrigin(), gameItem.GameStoreName())
	}
	if (MediaFile{FileKind: "executable"}).FileKindLabel() != "EXE" || (MediaFile{FileKind: "installer"}).FileKindLabel() != "Installer" {
		t.Fatalf("unexpected FileKindLabel")
	}
	if s, ok := NormalizeActionScope("anime"); !ok || s != ActionScopeItem {
		t.Fatalf("expected anime -> item, got %q %v", s, ok)
	}
	if s, ok := NormalizeActionScope("episode"); !ok || s != ActionScopeFile {
		t.Fatalf("expected episode -> file, got %q %v", s, ok)
	}

	uncLib := Library{ClientRootPath: `\\nas01\Archiv\Animes\`}
	if got := uncLib.MapFolderPath("Frieren S01", ""); got != `\\nas01\Archiv\Animes\Frieren S01` {
		t.Fatalf("unexpected UNC folder path: %q", got)
	}
	if got := uncLib.MapFilePath("Frieren S01", "Specials/OVA.mkv", ""); got != `\\nas01\Archiv\Animes\Frieren S01\Specials\OVA.mkv` {
		t.Fatalf("unexpected UNC file path: %q", got)
	}

	posixLib := Library{ClientRootPath: "/media/animes/"}
	if got := posixLib.MapFilePath("Show", `Season1\Ep01.mkv`, ""); got != "/media/animes/Show/Season1/Ep01.mkv" {
		t.Fatalf("unexpected POSIX file path: %q", got)
	}
}
