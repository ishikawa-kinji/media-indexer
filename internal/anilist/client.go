package anilist

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"anime-indexer/internal/model"
)

const (
	// DefaultAPIBaseURL is the production AniList GraphQL endpoint.
	DefaultAPIBaseURL = "https://graphql.anilist.co"
	defaultUserAgent  = "AnimeIndexer/2.0"
	defaultRetryWait  = 10 * time.Second
	maxRetryWait      = 60 * time.Second
)

const aniListSearchQuery = `
query ($search: String) {
  Page(page: 1, perPage: 6) {
    media(search: $search, type: ANIME) {
      id
      idMal
      siteUrl
      format
      title {
        romaji
        english
        native
      }
      description(asHtml: false)
      episodes
      averageScore
      seasonYear
      status
      coverImage {
        extraLarge
        large
      }
      genres
      tags {
        name
        isMediaSpoiler
        isGeneralSpoiler
      }
    }
  }
}
`

const aniListByIDQuery = `
query ($id: Int) {
  Media(id: $id, type: ANIME) {
    id
    idMal
    siteUrl
    format
    title {
      romaji
      english
      native
    }
    description(asHtml: false)
    episodes
    averageScore
    seasonYear
    status
    coverImage {
      extraLarge
      large
    }
    genres
    tags {
      name
      isMediaSpoiler
      isGeneralSpoiler
    }
  }
}
`

type graphQLRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

type graphQLError struct {
	Message string `json:"message"`
	Status  int    `json:"status"`
}

type searchEnvelope struct {
	Data struct {
		Page struct {
			Media []model.AniListMedia `json:"media"`
		} `json:"Page"`
	} `json:"data"`
	Errors []graphQLError `json:"errors"`
}

type singleEnvelope struct {
	Data struct {
		Media *model.AniListMedia `json:"Media"`
	} `json:"data"`
	Errors []graphQLError `json:"errors"`
}

// Client communicates with the AniList GraphQL API and downloads cover artwork.
type Client struct {
	BaseURL          string
	HTTPClient       *http.Client
	UserAgent        string
	DefaultRetryWait time.Duration
}

// NewClient constructs a Client configured with sensible production defaults.
func NewClient() *Client {
	return &Client{
		BaseURL:          DefaultAPIBaseURL,
		HTTPClient:       &http.Client{Timeout: 20 * time.Second},
		UserAgent:        defaultUserAgent,
		DefaultRetryWait: defaultRetryWait,
	}
}

func (c *Client) effectiveBaseURL() string {
	if strings.TrimSpace(c.BaseURL) != "" {
		return c.BaseURL
	}
	return DefaultAPIBaseURL
}

func (c *Client) effectiveHTTPClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *Client) effectiveUserAgent() string {
	if c.UserAgent != "" {
		return c.UserAgent
	}
	return defaultUserAgent
}

func (c *Client) retryWaitDuration(resp *http.Response) time.Duration {
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil && secs >= 0 {
			d := time.Duration(secs) * time.Second
			if d > maxRetryWait {
				return maxRetryWait
			}
			return d
		}
	}
	if c.DefaultRetryWait > 0 {
		return c.DefaultRetryWait
	}
	return defaultRetryWait
}

func (c *Client) doGraphQL(ctx context.Context, query string, vars map[string]any, target any) error {
	payload, err := json.Marshal(graphQLRequest{
		Query:     query,
		Variables: vars,
	})
	if err != nil {
		return err
	}

	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.effectiveBaseURL(), bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.effectiveUserAgent())

		resp, err := c.effectiveHTTPClient().Do(req)
		if err != nil {
			return err
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			wait := c.retryWaitDuration(resp)
			resp.Body.Close()
			if attempt == maxAttempts {
				return fmt.Errorf("wiederholtes Rate Limit (HTTP 429)")
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			continue
		}

		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			return fmt.Errorf("nicht gefunden (404)")
		}

		if resp.StatusCode != http.StatusOK {
			bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
			resp.Body.Close()
			return fmt.Errorf("HTTP Status %d (%s)", resp.StatusCode, strings.TrimSpace(string(bodySnippet)))
		}

		err = json.NewDecoder(resp.Body).Decode(target)
		resp.Body.Close()
		return err
	}

	return fmt.Errorf("wiederholtes Rate Limit")
}

// SearchAnime searches AniList for anime matching searchQuery.
func (c *Client) SearchAnime(ctx context.Context, searchQuery string) ([]model.AniListMedia, error) {
	var result searchEnvelope
	if err := c.doGraphQL(ctx, aniListSearchQuery, map[string]any{"search": searchQuery}, &result); err != nil {
		return nil, err
	}
	if len(result.Errors) > 0 {
		return nil, fmt.Errorf("AniList API-Fehler: %s", result.Errors[0].Message)
	}
	return result.Data.Page.Media, nil
}

// FetchByID retrieves a single anime entry by AniList ID.
func (c *Client) FetchByID(ctx context.Context, id int) (*model.AniListMedia, error) {
	var result singleEnvelope
	if err := c.doGraphQL(ctx, aniListByIDQuery, map[string]any{"id": id}, &result); err != nil {
		return nil, err
	}
	if len(result.Errors) > 0 {
		return nil, fmt.Errorf("AniList API-Fehler: %s", result.Errors[0].Message)
	}
	if result.Data.Media == nil {
		return nil, fmt.Errorf("kein Anime mit ID %d gefunden", id)
	}
	return result.Data.Media, nil
}

// DownloadCover downloads cover image bytes from imageURL; returns nil if empty or download fails.
func (c *Client) DownloadCover(ctx context.Context, imageURL string) ([]byte, error) {
	if strings.TrimSpace(imageURL) == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.effectiveUserAgent())

	resp, err := c.effectiveHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Cover-Download HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 15<<20))
}
