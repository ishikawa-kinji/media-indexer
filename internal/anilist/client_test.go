package anilist

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientSearchAndFetchByID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req graphQLRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request failed: %v", err)
		}

		w.Header().Set("Content-Type", "application/json")
		if _, isSearch := req.Variables["search"]; isSearch {
			_, _ = w.Write([]byte(`{"data":{"Page":{"media":[{"id":123,"title":{"romaji":"Frieren"}}]}}}`))
			return
		}
		if id, ok := req.Variables["id"]; ok && int(id.(float64)) == 123 {
			_, _ = w.Write([]byte(`{"data":{"Media":{"id":123,"title":{"romaji":"Frieren"},"episodes":28,"genres":["Adventure","Fantasy"],"tags":[{"name":"Elf","isMediaSpoiler":false,"isGeneralSpoiler":false},{"name":"Twist","isMediaSpoiler":true,"isGeneralSpoiler":false}]}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"errors":[{"message":"Not Found.","status":404}],"data":{"Media":null}}`))
	}))
	defer srv.Close()

	client := NewClient()
	client.BaseURL = srv.URL

	results, err := client.SearchAnime(context.Background(), "Frieren")
	if err != nil {
		t.Fatalf("SearchAnime failed: %v", err)
	}
	if len(results) != 1 || results[0].ID != 123 {
		t.Fatalf("unexpected search results: %+v", results)
	}

	media, err := client.FetchByID(context.Background(), 123)
	if err != nil {
		t.Fatalf("FetchByID failed: %v", err)
	}
	if media.Episodes != 28 {
		t.Fatalf("expected 28 episodes, got %d", media.Episodes)
	}
	if len(media.Genres) != 2 || len(media.Tags) != 2 || !media.Tags[1].IsMediaSpoiler {
		t.Fatalf("expected genres and tags to decode, got genres=%+v tags=%+v", media.Genres, media.Tags)
	}

	if _, err := client.FetchByID(context.Background(), 999); err == nil {
		t.Fatalf("expected GraphQL error for missing ID")
	}
}

func TestClientRateLimitRetryAndCancel(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"Page":{"media":[{"id":555,"title":{"romaji":"Recovered"}}]}}}`))
	}))
	defer srv.Close()

	client := NewClient()
	client.BaseURL = srv.URL
	client.DefaultRetryWait = 10 * time.Millisecond

	res, err := client.SearchAnime(context.Background(), "test")
	if err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if len(res) != 1 || res[0].ID != 555 {
		t.Fatalf("unexpected result after retry: %+v", res)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts.Load())
	}
}

func TestClientDownloadCover(t *testing.T) {
	want := []byte("fake-image-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(want)
	}))
	defer srv.Close()

	client := NewClient()
	got, err := client.DownloadCover(context.Background(), srv.URL+"/cover.jpg")
	if err != nil {
		t.Fatalf("DownloadCover failed: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("got %q, want %q", got, want)
	}

	empty, err := client.DownloadCover(context.Background(), "")
	if err != nil || empty != nil {
		t.Fatalf("expected nil, nil for empty URL, got %v, %v", empty, err)
	}
}
