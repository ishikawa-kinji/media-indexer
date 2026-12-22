package provider

import (
	"context"

	"media-indexer/internal/model"
)

// MetadataProvider abstracts online or local metadata sources (AniList, TMDB, Steam, local_gallery, ...).
type MetadataProvider interface {
	ID() string
	DisplayName() string
	SupportedTypes() []model.MediaType
	SupportsOnlineSearch() bool
	RequiresAPIKey() bool
	CleanSearchTerm(folderName string) string
	SearchWebURL(query string) string
	Search(ctx context.Context, mediaType model.MediaType, query, apiKey string) ([]model.MetadataCandidate, error)
	FetchByExternalID(ctx context.Context, mediaType model.MediaType, rawID, apiKey string) (*model.MediaMetadata, error)
	InspectLocalFolder(ctx context.Context, mediaType model.MediaType, folderPath string) (*model.MediaMetadata, error)
	DownloadCover(ctx context.Context, coverURL string) ([]byte, error)
}
