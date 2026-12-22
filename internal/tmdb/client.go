package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"anime-indexer/internal/model"
)

const (
	// DefaultAPIBaseURL is the default TMDB v3 REST API endpoint.
	DefaultAPIBaseURL = "https://api.themoviedb.org/3"
	// DefaultImageBaseURL is the default TMDB poster image CDN prefix.
	DefaultImageBaseURL = "https://image.tmdb.org/t/p/w500"
	defaultLanguage     = "de-DE"
	fallbackLanguage    = "en-US"
	defaultUserAgent    = "MediaHub/3.0"
	maxCoverBytes       = 15 << 20
	maxSearchResults    = 10
)

var videoExtSet = map[string]bool{
	".mkv":  true,
	".mp4":  true,
	".avi":  true,
	".m4v":  true,
	".webm": true,
	".mov":  true,
	".ts":   true,
	".wmv":  true,
}

var (
	reSquareBrackets = regexp.MustCompile(`\[[^\]]*\]`)
	reParens         = regexp.MustCompile(`\([^)]*\)`)
	reParenYear      = regexp.MustCompile(`\(\s*(19\d\d|20\d\d)\s*\)`)
	reLooseYear      = regexp.MustCompile(`(?:^|[.\s_\[\(-])(19\d\d|20\d\d)(?:[.\s_\]\)-]|$)`)
	reSpaces         = regexp.MustCompile(`\s+`)
	reTMDBURL        = regexp.MustCompile(`(?i)themoviedb\.org/(movie|tv)/(\d+)`)
	rePrefixedID     = regexp.MustCompile(`(?i)^(movie|tv):(\d+)$`)
	rePlainDigits    = regexp.MustCompile(`^\d+$`)
)

var releaseTagSet = map[string]bool{
	"2160p": true, "1080p": true, "720p": true, "480p": true,
	"4k": true, "uhd": true, "hdr": true, "hdr10": true, "dv": true,
	"bluray": true, "blu-ray": true, "bdrip": true, "brrip": true,
	"web-dl": true, "webdl": true, "webrip": true, "web": true,
	"hdrip": true, "dvdrip": true, "hdtv": true,
	"x264": true, "x265": true, "h264": true, "h265": true, "hevc": true, "av1": true,
	"german": true, "ger": true, "english": true, "eng": true, "dl": true, "ml": true, "multi": true,
	"aac": true, "dts": true, "dtshd": true, "ac3": true, "eac3": true, "atmos": true, "truehd": true,
	"remux": true, "repack": true, "proper": true, "extended": true, "unrated": true,
	"s01": true, "s02": true, "s03": true, "s04": true, "s05": true,
}

// SearchResult represents a compact TMDB search match.
type SearchResult struct {
	ID            int
	Kind          string // "movie" or "tv"
	Title         string
	OriginalTitle string
	Year          int
	PosterPath    string
	CoverURL      string
	ExternalURL   string
}

// Client interacts with the TMDB v3 REST API.
type Client struct {
	baseURL      string
	imageBaseURL string
	language     string
	httpClient   *http.Client
}

// NewClient constructs a TMDB Client using default endpoints.
func NewClient() *Client {
	return NewClientWithBaseURL(DefaultAPIBaseURL, DefaultImageBaseURL, &http.Client{Timeout: 20 * time.Second})
}

// NewClientWithBaseURL constructs a TMDB Client with custom base and image URLs (primarily for tests).
func NewClientWithBaseURL(baseURL, imageBaseURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if b == "" {
		b = DefaultAPIBaseURL
	}
	img := strings.TrimRight(strings.TrimSpace(imageBaseURL), "/")
	if img == "" {
		img = DefaultImageBaseURL
	}
	return &Client{
		baseURL:      b,
		imageBaseURL: img,
		language:     defaultLanguage,
		httpClient:   httpClient,
	}
}

// CleanSearchQuery extracts a cleaned search title and optional release year from a folder or video filename.
func CleanSearchQuery(rawName string) (string, int) {
	stem := strings.TrimSpace(rawName)
	ext := strings.ToLower(filepath.Ext(stem))
	if videoExtSet[ext] {
		stem = strings.TrimSpace(strings.TrimSuffix(stem, filepath.Ext(stem)))
	}
	if stem == "" {
		return "", 0
	}

	year := 0
	work := stem
	if m := reParenYear.FindStringSubmatchIndex(work); len(m) >= 4 && m[0] > 0 {
		if y, err := strconv.Atoi(work[m[2]:m[3]]); err == nil {
			year = y
		}
		work = strings.TrimSpace(work[:m[0]]) + " " + strings.TrimSpace(work[m[1]:])
	} else if m := reLooseYear.FindStringSubmatchIndex(work); len(m) >= 4 && m[2] > 0 {
		prefix := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(work[:m[2]], ".", " "), "_", " "))
		if prefix != "" {
			if y, err := strconv.Atoi(work[m[2]:m[3]]); err == nil {
				year = y
			}
			// Keep the title part before the year + release tags (e.g. The.Matrix.1999.1080p.BluRay).
			work = prefix
		}
	}

	work = reSquareBrackets.ReplaceAllString(work, " ")
	work = reParens.ReplaceAllString(work, " ")
	work = strings.ReplaceAll(work, ".", " ")
	work = strings.ReplaceAll(work, "_", " ")

	tokens := strings.Fields(work)
	kept := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		low := strings.ToLower(strings.Trim(tok, "-"))
		if releaseTagSet[low] {
			break
		}
		kept = append(kept, tok)
	}

	cleaned := strings.TrimSpace(strings.Join(kept, " "))
	cleaned = strings.Trim(cleaned, "- ")
	cleaned = reSpaces.ReplaceAllString(cleaned, " ")
	if cleaned == "" {
		return stem, year
	}
	return cleaned, year
}

// ParseTMDBID parses a plain ID, prefixed ID ("movie:123", "tv:456"), or TMDB URL.
func ParseTMDBID(raw, defaultKind string) (string, int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", 0, errors.New("TMDB-ID darf nicht leer sein")
	}
	kind := strings.ToLower(strings.TrimSpace(defaultKind))
	if kind != "movie" && kind != "tv" {
		kind = "movie"
	}

	if rePlainDigits.MatchString(trimmed) {
		id, err := strconv.Atoi(trimmed)
		if err != nil || id <= 0 {
			return "", 0, fmt.Errorf("ungültige TMDB-ID: %q", raw)
		}
		return kind, id, nil
	}
	if m := rePrefixedID.FindStringSubmatch(trimmed); len(m) == 3 {
		id, err := strconv.Atoi(m[2])
		if err != nil || id <= 0 {
			return "", 0, fmt.Errorf("ungültige TMDB-ID: %q", raw)
		}
		return strings.ToLower(m[1]), id, nil
	}
	if m := reTMDBURL.FindStringSubmatch(trimmed); len(m) == 3 {
		id, err := strconv.Atoi(m[2])
		if err != nil || id <= 0 {
			return "", 0, fmt.Errorf("ungültige TMDB-URL: %q", raw)
		}
		return strings.ToLower(m[1]), id, nil
	}
	return "", 0, fmt.Errorf("TMDB-ID oder -URL nicht erkannt: %q", raw)
}

func applyAuth(req *http.Request, apiKey string) error {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return errors.New("TMDB API-Key fehlt. Bitte in config.json unter libraries.<Name>.api_key hinterlegen.")
	}
	if strings.HasPrefix(key, "eyJ") || strings.Count(key, ".") == 2 {
		req.Header.Set("Authorization", "Bearer "+key)
		return nil
	}
	q := req.URL.Query()
	q.Set("api_key", key)
	req.URL.RawQuery = q.Encode()
	return nil
}

func (c *Client) doJSON(ctx context.Context, path string, params url.Values, apiKey string, dst any) error {
	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return err
	}
	if params != nil {
		u.RawQuery = params.Encode()
	}

	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", defaultUserAgent)
		if err := applyAuth(req, apiKey); err != nil {
			return err
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return err
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return readErr
		}

		if resp.StatusCode == http.StatusUnauthorized {
			return errors.New("TMDB API-Key ungültig oder abgelaufen (HTTP 401)")
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < 2 {
			wait := 2 * time.Second
			if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
				if sec, convErr := strconv.Atoi(ra); convErr == nil && sec > 0 && sec <= 30 {
					wait = time.Duration(sec) * time.Second
				}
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
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("TMDB API Fehler (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return json.Unmarshal(body, dst)
	}
	return errors.New("TMDB Rate-Limit überschritten (HTTP 429)")
}

type tmdbSearchResponse struct {
	Results []struct {
		ID            int    `json:"id"`
		Title         string `json:"title"`
		OriginalTitle string `json:"original_title"`
		Name          string `json:"name"`
		OriginalName  string `json:"original_name"`
		ReleaseDate   string `json:"release_date"`
		FirstAirDate  string `json:"first_air_date"`
		PosterPath    string `json:"poster_path"`
	} `json:"results"`
}

// SearchMovie searches TMDB for movies (retrying without year if year yields zero matches).
func (c *Client) SearchMovie(ctx context.Context, query string, year int, apiKey string) ([]SearchResult, error) {
	results, err := c.search(ctx, "movie", query, year, apiKey)
	if err == nil && len(results) == 0 && year > 0 {
		results, err = c.search(ctx, "movie", query, 0, apiKey)
	}
	return results, err
}

// SearchTV searches TMDB for TV series (retrying without year if year yields zero matches).
func (c *Client) SearchTV(ctx context.Context, query string, year int, apiKey string) ([]SearchResult, error) {
	results, err := c.search(ctx, "tv", query, year, apiKey)
	if err == nil && len(results) == 0 && year > 0 {
		results, err = c.search(ctx, "tv", query, 0, apiKey)
	}
	return results, err
}

func (c *Client) search(ctx context.Context, kind, query string, year int, apiKey string) ([]SearchResult, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, nil
	}
	params := url.Values{}
	params.Set("query", trimmed)
	params.Set("language", c.language)
	params.Set("include_adult", "false")
	if year > 0 {
		if kind == "movie" {
			params.Set("year", strconv.Itoa(year))
		} else {
			params.Set("first_air_date_year", strconv.Itoa(year))
		}
	}

	var payload tmdbSearchResponse
	if err := c.doJSON(ctx, "/search/"+kind, params, apiKey, &payload); err != nil {
		return nil, err
	}

	limit := len(payload.Results)
	if limit > maxSearchResults {
		limit = maxSearchResults
	}
	out := make([]SearchResult, 0, limit)
	for i := 0; i < limit; i++ {
		r := payload.Results[i]
		title := strings.TrimSpace(r.Title)
		orig := strings.TrimSpace(r.OriginalTitle)
		date := r.ReleaseDate
		if kind == "tv" {
			title = strings.TrimSpace(r.Name)
			orig = strings.TrimSpace(r.OriginalName)
			date = r.FirstAirDate
		}
		if title == "" {
			title = orig
		}
		coverURL := ""
		if r.PosterPath != "" {
			coverURL = c.imageBaseURL + r.PosterPath
		}
		out = append(out, SearchResult{
			ID:            r.ID,
			Kind:          kind,
			Title:         title,
			OriginalTitle: orig,
			Year:          parseYearPrefix(date),
			PosterPath:    r.PosterPath,
			CoverURL:      coverURL,
			ExternalURL:   fmt.Sprintf("https://www.themoviedb.org/%s/%d", kind, r.ID),
		})
	}
	return out, nil
}

type tmdbGenre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type tmdbKeyword struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type tmdbMovieDetail struct {
	ID            int         `json:"id"`
	IMDbID        string      `json:"imdb_id"`
	Title         string      `json:"title"`
	OriginalTitle string      `json:"original_title"`
	Overview      string      `json:"overview"`
	ReleaseDate   string      `json:"release_date"`
	Runtime       int         `json:"runtime"`
	Status        string      `json:"status"`
	VoteAverage   float64     `json:"vote_average"`
	PosterPath    string      `json:"poster_path"`
	Genres        []tmdbGenre `json:"genres"`
	Keywords      struct {
		Keywords []tmdbKeyword `json:"keywords"`
	} `json:"keywords"`
}

type tmdbTVDetail struct {
	ID               int         `json:"id"`
	Name             string      `json:"name"`
	OriginalName     string      `json:"original_name"`
	Overview         string      `json:"overview"`
	FirstAirDate     string      `json:"first_air_date"`
	NumberOfEpisodes int         `json:"number_of_episodes"`
	NumberOfSeasons  int         `json:"number_of_seasons"`
	Status           string      `json:"status"`
	VoteAverage      float64     `json:"vote_average"`
	PosterPath       string      `json:"poster_path"`
	Genres           []tmdbGenre `json:"genres"`
	Keywords         struct {
		Results []tmdbKeyword `json:"results"`
	} `json:"keywords"`
}

// FetchMovie retrieves full movie details in de-DE with en-US fallback for empty overviews.
func (c *Client) FetchMovie(ctx context.Context, id int, apiKey string) (*model.MediaMetadata, error) {
	params := url.Values{}
	params.Set("language", c.language)
	params.Set("append_to_response", "keywords")

	var detail tmdbMovieDetail
	if err := c.doJSON(ctx, fmt.Sprintf("/movie/%d", id), params, apiKey, &detail); err != nil {
		return nil, err
	}

	overview := strings.TrimSpace(detail.Overview)
	title := strings.TrimSpace(detail.Title)
	if overview == "" || title == "" {
		fbParams := url.Values{}
		fbParams.Set("language", fallbackLanguage)
		var fb tmdbMovieDetail
		if err := c.doJSON(ctx, fmt.Sprintf("/movie/%d", id), fbParams, apiKey, &fb); err == nil {
			if overview == "" {
				overview = strings.TrimSpace(fb.Overview)
			}
			if title == "" {
				title = strings.TrimSpace(fb.Title)
			}
		}
	}
	if title == "" {
		title = strings.TrimSpace(detail.OriginalTitle)
	}

	coverURL := ""
	if detail.PosterPath != "" {
		coverURL = c.imageBaseURL + detail.PosterPath
	}
	return &model.MediaMetadata{
		ExternalSource: "tmdb",
		ExternalID:     strconv.Itoa(id),
		ExternalURL:    fmt.Sprintf("https://www.themoviedb.org/movie/%d", id),
		Title:          title,
		TitleEnglish:   "", // Keep empty so DisplayTitle prefers German Title over TitleEnglish.
		TitleNative:    strings.TrimSpace(detail.OriginalTitle),
		Description:    overview,
		UnitCount:      1,
		Score:          roundScore(detail.VoteAverage),
		Year:           parseYearPrefix(detail.ReleaseDate),
		Status:         strings.TrimSpace(detail.Status),
		CoverURL:       coverURL,
		Extra: map[string]any{
			"tmdb_kind":       "movie",
			"imdb_id":         strings.TrimSpace(detail.IMDbID),
			"runtime_minutes": detail.Runtime,
		},
		MetaItems: mergeTMDBMeta(detail.Genres, detail.Keywords.Keywords),
	}, nil
}

// FetchTV retrieves full TV series details in de-DE with en-US fallback for empty overviews.
func (c *Client) FetchTV(ctx context.Context, id int, apiKey string) (*model.MediaMetadata, error) {
	params := url.Values{}
	params.Set("language", c.language)
	params.Set("append_to_response", "keywords")

	var detail tmdbTVDetail
	if err := c.doJSON(ctx, fmt.Sprintf("/tv/%d", id), params, apiKey, &detail); err != nil {
		return nil, err
	}

	overview := strings.TrimSpace(detail.Overview)
	title := strings.TrimSpace(detail.Name)
	if overview == "" || title == "" {
		fbParams := url.Values{}
		fbParams.Set("language", fallbackLanguage)
		var fb tmdbTVDetail
		if err := c.doJSON(ctx, fmt.Sprintf("/tv/%d", id), fbParams, apiKey, &fb); err == nil {
			if overview == "" {
				overview = strings.TrimSpace(fb.Overview)
			}
			if title == "" {
				title = strings.TrimSpace(fb.Name)
			}
		}
	}
	if title == "" {
		title = strings.TrimSpace(detail.OriginalName)
	}

	coverURL := ""
	if detail.PosterPath != "" {
		coverURL = c.imageBaseURL + detail.PosterPath
	}
	return &model.MediaMetadata{
		ExternalSource: "tmdb",
		ExternalID:     strconv.Itoa(id),
		ExternalURL:    fmt.Sprintf("https://www.themoviedb.org/tv/%d", id),
		Title:          title,
		TitleEnglish:   "", // Keep empty so DisplayTitle prefers German Title over TitleEnglish.
		TitleNative:    strings.TrimSpace(detail.OriginalName),
		Description:    overview,
		UnitCount:      detail.NumberOfEpisodes,
		Score:          roundScore(detail.VoteAverage),
		Year:           parseYearPrefix(detail.FirstAirDate),
		Status:         strings.TrimSpace(detail.Status),
		CoverURL:       coverURL,
		Extra: map[string]any{
			"tmdb_kind":         "tv",
			"number_of_seasons": detail.NumberOfSeasons,
		},
		MetaItems: mergeTMDBMeta(detail.Genres, detail.Keywords.Results),
	}, nil
}

// DownloadCover downloads a poster image from coverURL up to maxCoverBytes.
func (c *Client) DownloadCover(ctx context.Context, coverURL string) ([]byte, error) {
	if strings.TrimSpace(coverURL) == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, coverURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Cover-Download HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxCoverBytes))
}

func mergeTMDBMeta(genres []tmdbGenre, keywords []tmdbKeyword) []model.MetaItem {
	seen := make(map[string]struct{}, len(genres)+len(keywords))
	out := make([]model.MetaItem, 0, len(genres)+len(keywords))
	add := func(typ, raw string) {
		name := strings.TrimSpace(raw)
		if name == "" {
			return
		}
		key := typ + "\x00" + strings.ToLower(name)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, model.MetaItem{Type: typ, Name: name})
	}
	for _, g := range genres {
		add(model.MetaTypeGenre, g.Name)
	}
	for _, k := range keywords {
		add(model.MetaTypeTag, k.Name)
	}
	return out
}

func parseYearPrefix(dateStr string) int {
	if len(dateStr) < 4 {
		return 0
	}
	y, err := strconv.Atoi(dateStr[:4])
	if err != nil || y < 1800 {
		return 0
	}
	return y
}

func roundScore(v float64) float64 {
	return float64(int(v*10+0.5)) / 10
}
