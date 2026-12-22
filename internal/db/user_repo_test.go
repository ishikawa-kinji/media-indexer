package db

import (
	"context"
	"testing"

	"anime-indexer/internal/model"
)

func TestUserRepositoryAndPerUserIsolation(t *testing.T) {
	mediaRepo, libRepo, rawDB := openTestRepos(t)
	userRepo := NewUserRepository(rawDB)
	ctx := context.Background()

	lib, err := libRepo.Create(ctx, model.Library{
		Name:      "Animes",
		MediaType: model.MediaTypeAnime,
		Provider:  "anilist",
		RootPath:  `D:\Animes`,
	})
	if err != nil {
		t.Fatal(err)
	}

	u1, err := userRepo.EnsureUser(ctx, "steve", "Steve")
	if err != nil {
		t.Fatalf("EnsureUser failed: %v", err)
	}
	u1Again, err := userRepo.EnsureUser(ctx, "STEVE", "Ignored")
	if err != nil || u1.ID != u1Again.ID {
		t.Fatalf("EnsureUser case-insensitive check failed: %v", err)
	}

	u2, err := userRepo.CreateUser(ctx, "alice", "Alice")
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	if _, err := userRepo.CreateUser(ctx, "ALICE", ""); err == nil {
		t.Fatalf("expected error for duplicate username")
	}

	if err := mediaRepo.Upsert(ctx, &model.MediaItem{
		LibraryID:  lib.ID,
		MediaType:  model.MediaTypeAnime,
		FolderName: "TestShow",
		FolderPath: `D:\Animes\TestShow`,
		ExternalID: "123",
		Title:      "Test Show",
		UnitCount:  12,
	}, nil); err != nil {
		t.Fatal(err)
	}
	savedItem, err := mediaRepo.GetByFolderName(ctx, lib.ID, "TestShow")
	if err != nil {
		t.Fatal(err)
	}

	if err := userRepo.UpsertMediaState(ctx, model.UserMediaState{
		UserID:        u1.ID,
		MediaItemID:   savedItem.ID,
		WatchStatus:   model.WatchCompleted,
		ProgressCount: 12,
		IsFavorite:    true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := userRepo.UpsertMediaState(ctx, model.UserMediaState{
		UserID:        u2.ID,
		MediaItemID:   savedItem.ID,
		WatchStatus:   model.WatchWatching,
		ProgressCount: 3,
		IsFavorite:    false,
	}); err != nil {
		t.Fatal(err)
	}

	listU1, err := mediaRepo.ListByLibraryForUser(ctx, lib.ID, u1.ID)
	if err != nil || len(listU1) != 1 {
		t.Fatalf("ListByLibraryForUser u1 failed: %v", err)
	}
	if listU1[0].EffectiveWatchStatus() != model.WatchCompleted || listU1[0].ProgressCount() != 12 || !listU1[0].IsFavorite() {
		t.Fatalf("unexpected u1 state: %+v", listU1[0].UserState)
	}

	gotU2, err := mediaRepo.GetByIDForUser(ctx, savedItem.ID, u2.ID)
	if err != nil {
		t.Fatalf("GetByIDForUser u2 failed: %v", err)
	}
	if gotU2.EffectiveWatchStatus() != model.WatchWatching || gotU2.ProgressCount() != 3 || gotU2.IsFavorite() {
		t.Fatalf("unexpected u2 state: %+v", gotU2.UserState)
	}

	if err := mediaRepo.DeleteByID(ctx, savedItem.ID); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := rawDB.QueryRow(`SELECT COUNT(*) FROM user_media_state`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("expected 0 user_media_state rows after cascade delete, got %d err=%v", remaining, err)
	}
}
