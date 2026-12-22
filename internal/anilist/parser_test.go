package anilist

import (
	"testing"

	"anime-indexer/internal/model"
)

func TestCleanFolderName(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"[SubsPlease] Frieren S01 (1080p)", "Frieren"},
		{"Arifureta S02", "Arifureta Season 2"},
		{"Overlord Staffel 03 [GER]", "Overlord Season 3"},
		{"Solo Leveling Season 1", "Solo Leveling"},
		{"  My   Anime  (2024)  ", "My Anime"},
	}

	for _, tc := range tests {
		if got := CleanFolderName(tc.in); got != tc.want {
			t.Errorf("CleanFolderName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCleanSynopsis(t *testing.T) {
	raw := "  Line 1<br>Line 2<br/><i>Italic</i><BR />End  "
	want := "Line 1\nLine 2\nItalic\nEnd"
	if got := CleanSynopsis(raw); got != want {
		t.Fatalf("CleanSynopsis = %q, want %q", got, want)
	}
}

func TestParseAniListID(t *testing.T) {
	valid := []struct {
		in   string
		want int
	}{
		{"180523", 180523},
		{"  162804 ", 162804},
		{"https://anilist.co/anime/100668", 100668},
		{"https://anilist.co/anime/100668/Arifureta-Shokugyou-de-Sekai-Saikyou/", 100668},
		{"http://ANILIST.CO/anime/112323/slug?tab=overview#top", 112323},
	}
	for _, tc := range valid {
		got, err := ParseAniListID(tc.in)
		if err != nil {
			t.Errorf("ParseAniListID(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseAniListID(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"0",
		"-5",
		"https://example.com/anime/12345",
		"https://anilist.co/manga/12345",
		"abc123",
	}
	for _, raw := range invalid {
		if got, err := ParseAniListID(raw); err == nil {
			t.Errorf("ParseAniListID(%q) expected error, got %d", raw, got)
		}
	}
}

func TestMediaToMetadata(t *testing.T) {
	m := &model.AniListMedia{
		ID:           101,
		IDMal:        202,
		Format:       "TV",
		Description:  "Hello<br>World",
		Episodes:     24,
		AverageScore: 87,
		SeasonYear:   2024,
		Status:       "FINISHED",
	}
	m.Title.Romaji = "Romaji"
	m.Title.English = "English"
	m.Title.Native = "Native"
	m.CoverImage.Large = "https://img/large.jpg"

	meta := MediaToMetadata(m)
	if meta.ExternalSource != "anilist" || meta.ExternalID != "101" || meta.ExternalURL != "https://anilist.co/anime/101" {
		t.Fatalf("unexpected external info: %+v", meta)
	}
	if meta.Score != 8.7 || meta.CoverURL != "https://img/large.jpg" || meta.Description != "Hello\nWorld" {
		t.Fatalf("unexpected converted fields: %+v", meta)
	}
	if meta.Extra["mal_id"] != 202 || meta.Extra["format"] != "TV" {
		t.Fatalf("unexpected Extra fields: %+v", meta.Extra)
	}
}

func TestBuildMetaItems(t *testing.T) {
	genres := []string{"Adventure", "Fantasy", "  ", "adventure"}
	tags := []model.AniListTag{
		{Name: "Isekai", IsMediaSpoiler: false, IsGeneralSpoiler: false},
		{Name: "fantasy", IsMediaSpoiler: false, IsGeneralSpoiler: false}, // overlaps with genre -> skipped
		{Name: "Major Twist", IsMediaSpoiler: true, IsGeneralSpoiler: false},
		{Name: "Ending Spoiler", IsMediaSpoiler: false, IsGeneralSpoiler: true},
		{Name: "Isekai", IsMediaSpoiler: true, IsGeneralSpoiler: false}, // duplicate tag -> skipped
	}

	got := BuildMetaItems(genres, tags)
	if len(got) != 5 {
		t.Fatalf("expected 5 meta items, got %d: %+v", len(got), got)
	}

	want := []model.MetaItem{
		{Type: model.MetaTypeGenre, Name: "Adventure", Hidden: false},
		{Type: model.MetaTypeGenre, Name: "Fantasy", Hidden: false},
		{Type: model.MetaTypeTag, Name: "Isekai", Hidden: false},
		{Type: model.MetaTypeTag, Name: "Major Twist", Hidden: true},
		{Type: model.MetaTypeTag, Name: "Ending Spoiler", Hidden: true},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("item[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
