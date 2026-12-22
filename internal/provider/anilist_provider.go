package provider

import (
	"context"
	"net/url"

	"media-indexer/internal/anilist"
	"media-indexer/internal/model"
)

// AniListProvider adapts the AniList GraphQL client to the generic MetadataProvider interface.
type AniListProvider struct {
	client *anilist.Client
}

// NewAniListProvider creates an AniListProvider backed by client.
func NewAniListProvider(client *anilist.Client) *AniListProvider {
	return &AniListProvider{client: client}
}

func (p *AniListProvider) ID() string { return "anilist" }

func (p *AniListProvider) DisplayName() string { return "AniList" }

func (p *AniListProvider) SupportedTypes() []model.MediaType {
	return []model.MediaType{model.MediaTypeAnime}
}

func (p *AniListProvider) SupportsOnlineSearch() bool { return true }

func (p *AniListProvider) RequiresAPIKey() bool { return false }

func (p *AniListProvider) CleanSearchTerm(folderName string) string {
	return anilist.CleanFolderName(folderName)
}

func (p *AniListProvider) SearchWebURL(query string) string {
	return "https://anilist.co/search/anime?search=" + url.QueryEscape(query)
}

func (p *AniListProvider) Search(ctx context.Context, _ model.MediaType, query, _ string) ([]model.MetadataCandidate, error) {
	items, err := p.client.SearchAnime(ctx, query)
	if err != nil {
		return nil, err
	}

	candidates := make([]model.MetadataCandidate, 0, len(items))
	for i := range items {
		media := items[i]
		meta := anilist.MediaToMetadata(&media)
		candidates = append(candidates, model.MetadataCandidate{
			ExternalID:  meta.ExternalID,
			Title:       media.Title.Romaji,
			TitleAlt:    media.Title.English,
			Format:      media.Format,
			Year:        media.SeasonYear,
			UnitCount:   media.Episodes,
			CoverURL:    media.CoverImage.Large,
			ExternalURL: meta.ExternalURL,
			Raw:         meta,
		})
	}
	return candidates, nil
}

func (p *AniListProvider) FetchByExternalID(ctx context.Context, _ model.MediaType, rawID, _ string) (*model.MediaMetadata, error) {
	id, err := anilist.ParseAniListID(rawID)
	if err != nil {
		return nil, err
	}
	media, err := p.client.FetchByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return anilist.MediaToMetadata(media), nil
}

func (p *AniListProvider) InspectLocalFolder(_ context.Context, _ model.MediaType, _ string) (*model.MediaMetadata, error) {
	return nil, nil
}

func (p *AniListProvider) DownloadCover(ctx context.Context, coverURL string) ([]byte, error) {
	return p.client.DownloadCover(ctx, coverURL)
}
