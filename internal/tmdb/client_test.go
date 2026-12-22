package tmdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCleanSearchQueryAndParseID(t *testing.T) {
	tests := []struct {
		in       string
		wantQ    string
		wantYear int
	}{
		{"Inception (2010).mkv", "Inception", 2010},
		{"The.Matrix.1999.1080p.BluRay.x264.mkv", "The Matrix", 1999},
		{"Breaking Bad [Complete]", "Breaking Bad", 0},
		{"2001 Space Odyssey", "2001 Space Odyssey", 0},
	}
	for _, tc := range tests {
		q, y := CleanSearchQuery(tc.in)
		if q != tc.wantQ || y != tc.wantYear {
			t.Errorf("CleanSearchQuery(%q) = (%q, %d), want (%q, %d)", tc.in, q, y, tc.wantQ, tc.wantYear)
		}
	}

	kind, id, err := ParseTMDBID("27205", "movie")
	if err != nil || kind != "movie" || id != 27205 {
		t.Fatalf("ParseTMDBID plain failed: %q %d %v", kind, id, err)
	}
	kind, id, err = ParseTMDBID("tv:1399", "movie")
	if err != nil || kind != "tv" || id != 1399 {
		t.Fatalf("ParseTMDBID prefixed failed: %q %d %v", kind, id, err)
	}
	kind, id, err = ParseTMDBID("https://www.themoviedb.org/movie/27205-inception", "tv")
	if err != nil || kind != "movie" || id != 27205 {
		t.Fatalf("ParseTMDBID URL failed: %q %d %v", kind, id, err)
	}
	if _, _, err := ParseTMDBID("not-an-id", "movie"); err == nil {
		t.Fatal("expected error for invalid TMDB input")
	}
}

func TestClientSearchFetchFallbackAndAuthModes(t *testing.T) {
	var seenBearer, seenQueryKey, seenFallbackLang bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/search/movie":
			if r.URL.Query().Get("api_key") == "v3key" {
				seenQueryKey = true
			}
			// Simulate empty result when year is present, non-empty without year
			if r.URL.Query().Get("year") != "" {
				_, _ = w.Write([]byte(`{"results":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"results":[{"id":27205,"title":"Inception","original_title":"Inception","release_date":"2010-07-16","poster_path":"/inc.jpg"}]}`))
		case "/movie/27205":
			if r.URL.Query().Get("language") == "en-US" {
				seenFallbackLang = true
				_, _ = w.Write([]byte(`{"id":27205,"title":"Inception EN","overview":"English fallback overview."}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"id": 27205,
				"imdb_id": "tt1375666",
				"title": "Inception (DE)",
				"original_title": "Inception",
				"overview": "",
				"release_date": "2010-07-16",
				"runtime": 148,
				"status": "Released",
				"vote_average": 8.36,
				"poster_path": "/inc.jpg",
				"genres": [{"id": 28, "name": "Action"}],
				"keywords": {"keywords": [{"id": 1, "name": "dream"}]}
			}`))
		case "/tv/1399":
			if r.Header.Get("Authorization") == "Bearer eyJ.fake.token" {
				seenBearer = true
			}
			_, _ = w.Write([]byte(`{
				"id": 1399,
				"name": "Game of Thrones",
				"original_name": "Game of Thrones",
				"overview": "Deutsche Beschreibung.",
				"first_air_date": "2011-04-17",
				"number_of_episodes": 73,
				"number_of_seasons": 8,
				"status": "Ended",
				"vote_average": 8.4,
				"poster_path": "/got.jpg",
				"genres": [{"id": 18, "name": "Drama"}],
				"keywords": {"results": [{"id": 2, "name": "fantasy"}]}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewClientWithBaseURL(srv.URL, srv.URL+"/img", srv.Client())
	ctx := context.Background()

	if _, err := client.SearchMovie(ctx, "Inception", 2010, ""); err == nil {
		t.Fatal("expected missing API key error")
	}

	results, err := client.SearchMovie(ctx, "Inception", 2010, "v3key")
	if err != nil || len(results) != 1 || results[0].ID != 27205 || !seenQueryKey {
		t.Fatalf("SearchMovie failed: results=%+v err=%v seenQueryKey=%v", results, err, seenQueryKey)
	}

	movieMeta, err := client.FetchMovie(ctx, 27205, "v3key")
	if err != nil {
		t.Fatalf("FetchMovie failed: %v", err)
	}
	if !seenFallbackLang || movieMeta.Description != "English fallback overview." {
		t.Fatalf("expected en-US overview fallback, got %q", movieMeta.Description)
	}
	if movieMeta.Title != "Inception (DE)" || movieMeta.TitleEnglish != "" || movieMeta.UnitCount != 1 {
		t.Fatalf("unexpected movie metadata titles/unit: %+v", movieMeta)
	}
	if len(movieMeta.MetaItems) != 2 {
		t.Fatalf("expected 2 meta items (genre+keyword), got %+v", movieMeta.MetaItems)
	}

	tvMeta, err := client.FetchTV(ctx, 1399, "eyJ.fake.token")
	if err != nil || !seenBearer || tvMeta.UnitCount != 73 || tvMeta.Description != "Deutsche Beschreibung." {
		t.Fatalf("FetchTV failed: meta=%+v err=%v seenBearer=%v", tvMeta, err, seenBearer)
	}
}
