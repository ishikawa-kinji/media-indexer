package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"media-indexer/internal/model"
)

func TestGameStateRepositoryPerDeviceAndCascade(t *testing.T) {
	mediaRepo, libRepo, rawDB := openTestRepos(t)
	userRepo := NewUserRepository(rawDB)
	gameRepo := NewGameStateRepository(rawDB)
	ctx := context.Background()

	user, err := userRepo.EnsureUser(ctx, "gamer", "Gamer")
	if err != nil {
		t.Fatal(err)
	}
	lib, err := libRepo.Create(ctx, model.Library{
		Name:      "Spiele",
		MediaType: model.MediaTypeGame,
		Provider:  "local_game",
		RootPath:  `D:\GamesArchive`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mediaRepo.Upsert(ctx, &model.MediaItem{
		LibraryID:      lib.ID,
		MediaType:      model.MediaTypeGame,
		FolderName:     "Hades",
		FolderPath:     `D:\GamesArchive\Hades`,
		ExternalSource: "local_game",
		Title:          "Hades",
	}, nil); err != nil {
		t.Fatal(err)
	}
	item, err := mediaRepo.GetByFolderName(ctx, lib.ID, "Hades")
	if err != nil {
		t.Fatal(err)
	}

	// Initially unset
	if _, err := gameRepo.Get(ctx, user.ID, "Gaming-PC", item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows initially, got %v", err)
	}

	// Install on Gaming-PC only
	if err := gameRepo.Upsert(ctx, model.ClientGameState{
		UserID:       user.ID,
		DeviceID:     "Gaming-PC",
		MediaItemID:  item.ID,
		InstallState: model.GameInstalled,
		InstallPath:  `D:\Installed\Hades`,
		LaunchPath:   `D:\Installed\Hades\Hades.exe`,
	}); err != nil {
		t.Fatal(err)
	}

	gotPC, err := gameRepo.Get(ctx, user.ID, "Gaming-PC", item.ID)
	if err != nil || !gotPC.IsInstalled() || gotPC.LaunchPath != `D:\Installed\Hades\Hades.exe` {
		t.Fatalf("unexpected Gaming-PC state: %+v err=%v", gotPC, err)
	}

	// Laptop stays isolated
	if _, err := gameRepo.Get(ctx, user.ID, "Laptop", item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected Laptop isolated (ErrNoRows), got %v", err)
	}

	statesPC, err := gameRepo.ListByLibraryForClient(ctx, lib.ID, user.ID, "Gaming-PC")
	if err != nil || len(statesPC) != 1 || !statesPC[item.ID].IsInstalled() {
		t.Fatalf("ListByLibraryForClient failed: %+v err=%v", statesPC, err)
	}

	devices, err := gameRepo.ListDevicesForUser(ctx, user.ID)
	if err != nil || len(devices) != 2 || devices[0] != "default" || devices[1] != "Gaming-PC" {
		t.Fatalf("ListDevicesForUser = %+v err=%v", devices, err)
	}

	// Cascade delete on media item deletion
	if err := mediaRepo.DeleteByID(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := gameRepo.Get(ctx, user.ID, "Gaming-PC", item.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected cascade delete of client_game_state, got %v", err)
	}
}
