package provider

import (
	"context"
	"fmt"
	"net/url"

	"anime-indexer/internal/model"
	"anime-indexer/internal/tmdb"
)

// TMDBProvider adapts the TMDB HTTP client to MetadataProvider for movies and TV series.
type TMDBProvider struct {
	client *tmdb.Client
}

// NewTMDBProvider creates a TMDBProvider backed by client.
func NewTMDBProvider(client *tmdb.Client) *TMDBProvider {
	return &TMDBProvider{client: client}
}

func (p *TMDBProvider) ID() string { return "tmdb" }

func (p *TMDBProvider) DisplayName() string { return "TMDB (Filme & Serien)" }

func (p *TMDBProvider) SupportedTypes() []model.MediaType {
	return []model.MediaType{model.MediaTypeMovie, model.MediaTypeSeries}
}

func (p *TMDBProvider) SupportsOnlineSearch() bool { return true }

func (p *TMDBProvider) RequiresAPIKey() bool { return true }

func (p *TMDBProvider) CleanSearchTerm(folderName string) string {
	q, y := tmdb.CleanSearchQuery(folderName)
	if y > 0 && q != "" {
		return fmt.Sprintf("%s (%d)", q, y)
	}
	return q
}

func (p *TMDBProvider) SearchWebURL(query string) string {
	return "https://www.themoviedb.org/search?query=" + url.QueryEscape(query)
}

func (p *TMDBProvider) Search(ctx context.Context, mediaType model.MediaType, query, apiKey string) ([]model.MetadataCandidate, error) {
	cleanQ, year := tmdb.CleanSearchQuery(query)
	if cleanQ == "" {
		return nil, nil
	}

	var (
		results []tmdb.SearchResult
		err     error
	)
	if mediaType == model.MediaTypeSeries {
		results, err = p.client.SearchTV(ctx, cleanQ, year, apiKey)
	} else {
		results, err = p.client.SearchMovie(ctx, cleanQ, year, apiKey)
	}
	if err != nil {
		return nil, err
	}

	out := make([]model.MetadataCandidate, 0, len(results))
	for _, r := range results {
		format := "Film"
		if r.Kind == "tv" {
			format = "Serie"
		}
		titleAlt := r.OriginalTitle
		if titleAlt == r.Title {
			titleAlt = ""
		}
		out = append(out, model.MetadataCandidate{
			ExternalID:  fmt.Sprintf("%d", r.ID),
			Title:       r.Title,
			TitleAlt:    titleAlt,
			Format:      format,
			Year:        r.Year,
			CoverURL:    r.CoverURL,
			ExternalURL: r.ExternalURL,
			Raw:         nil, // Force FetchByExternalID to obtain keywords, overview fallback, and runtime/episodes.
		})
	}
	return out, nil
}

func (p *TMDBProvider) FetchByExternalID(ctx context.Context, mediaType model.MediaType, rawID, apiKey string) (*model.MediaMetadata, error) {
	defaultKind := "movie"
	if mediaType == model.MediaTypeSeries {
		defaultKind = "tv"
	}
	kind, id, err := tmdb.ParseTMDBID(rawID, defaultKind)
	if err != nil {
		return nil, err
	}
	if kind == "tv" {
		return p.client.FetchTV(ctx, id, apiKey)
	}
	return p.client.FetchMovie(ctx, id, apiKey)
}

func (p *TMDBProvider) InspectLocalFolder(context.Context, model.MediaType, string) (*model.MediaMetadata, error) {
	return nil, nil
}

func (p *TMDBProvider) DownloadCover(ctx context.Context, coverURL string) ([]byte, error) {
	return p.client.DownloadCover(ctx, coverURL)
}
