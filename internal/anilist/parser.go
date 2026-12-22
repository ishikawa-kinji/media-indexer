package anilist

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"media-indexer/internal/model"
)

var (
	reBrackets   = regexp.MustCompile(`\[.*?\]|\(.*?\)`)
	reSeason     = regexp.MustCompile(`(?i)\b(season|staffel|s)\s*0*(\d+)\b`)
	reBreakTags  = regexp.MustCompile(`(?i)<br\s*/?>`)
	reHTMLTags   = regexp.MustCompile(`<.*?>`)
	reAniListURL = regexp.MustCompile(`(?i)anilist\.co/anime/(\d+)`)
	rePlainInt   = regexp.MustCompile(`^\d+$`)
)

// CleanFolderName removes release tags in brackets/parentheses and normalizes season markers for AniList search.
func CleanFolderName(name string) string {
	cleaned := reBrackets.ReplaceAllString(name, "")
	cleaned = reSeason.ReplaceAllStringFunc(cleaned, func(match string) string {
		submatches := reSeason.FindStringSubmatch(match)
		if len(submatches) >= 3 {
			seasonNum, err := strconv.Atoi(submatches[2])
			if err == nil && seasonNum > 1 {
				return fmt.Sprintf("Season %d", seasonNum)
			}
		}
		return ""
	})
	return strings.TrimSpace(strings.Join(strings.Fields(cleaned), " "))
}

// CleanSynopsis converts HTML line breaks into newlines and strips remaining HTML tags.
func CleanSynopsis(desc string) string {
	cleaned := reBreakTags.ReplaceAllString(desc, "\n")
	cleaned = reHTMLTags.ReplaceAllString(cleaned, "")
	return strings.TrimSpace(cleaned)
}

// ParseAniListID extracts a positive AniList anime ID from a plain integer string or an anilist.co/anime/<id> URL.
func ParseAniListID(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, errors.New("leere Eingabe – bitte AniList-ID oder AniList-URL eingeben")
	}

	var idStr string
	if m := reAniListURL.FindStringSubmatch(trimmed); len(m) >= 2 {
		idStr = m[1]
	} else if rePlainInt.MatchString(trimmed) {
		idStr = trimmed
	} else {
		return 0, fmt.Errorf("ungültige AniList-ID oder URL: '%s'", trimmed)
	}

	id, err := strconv.Atoi(idStr)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("AniList-ID muss eine positive Zahl sein: '%s'", trimmed)
	}
	return id, nil
}

// BuildMetaItems merges AniList genres and tags into deduplicated MetaItems, preserving AniList casing
// and marking spoiler tags with Hidden = true.
func BuildMetaItems(genres []string, tags []model.AniListTag) []model.MetaItem {
	items := make([]model.MetaItem, 0, len(genres)+len(tags))
	seen := make(map[string]bool, len(genres)+len(tags))

	for _, g := range genres {
		name := strings.TrimSpace(g)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, model.MetaItem{
			Type:   model.MetaTypeGenre,
			Name:   name,
			Hidden: false,
		})
	}

	for _, t := range tags {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, model.MetaItem{
			Type:   model.MetaTypeTag,
			Name:   name,
			Hidden: t.IsMediaSpoiler || t.IsGeneralSpoiler,
		})
	}

	return items
}

// MediaToMetadata converts an AniListMedia API result into normalized MediaMetadata.
func MediaToMetadata(media *model.AniListMedia) *model.MediaMetadata {
	coverURL := media.CoverImage.ExtraLarge
	if coverURL == "" {
		coverURL = media.CoverImage.Large
	}

	siteURL := strings.TrimSpace(media.SiteURL)
	if siteURL == "" && media.ID > 0 {
		siteURL = fmt.Sprintf("https://anilist.co/anime/%d", media.ID)
	}

	extra := map[string]any{}
	if media.IDMal > 0 {
		extra["mal_id"] = media.IDMal
	}
	if strings.TrimSpace(media.Format) != "" {
		extra["format"] = media.Format
	}

	return &model.MediaMetadata{
		ExternalSource: "anilist",
		ExternalID:     strconv.Itoa(media.ID),
		ExternalURL:    siteURL,
		Title:          media.Title.Romaji,
		TitleEnglish:   media.Title.English,
		TitleNative:    media.Title.Native,
		Description:    CleanSynopsis(media.Description),
		UnitCount:      media.Episodes,
		Score:          float64(media.AverageScore) / 10.0,
		Year:           media.SeasonYear,
		Status:         media.Status,
		Extra:          extra,
		CoverURL:       coverURL,
		MetaItems:      BuildMetaItems(media.Genres, media.Tags),
	}
}
