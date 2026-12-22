package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"media-indexer/internal/model"
	"media-indexer/internal/tmdb"
)

func TestTMDBProviderSearchAndFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/search/tv":
			_, _ = w.Write([]byte(`{"results":[{"id":1399,"name":"Game of Thrones","original_name":"Game of Thrones","first_air_date":"2011-04-17","poster_path":"/got.jpg"}]}`))
		case "/tv/1399":
			_, _ = w.Write([]byte(`{"id":1399,"name":"Game of Thrones","original_name":"Game of Thrones","overview":"Drama in Westeros.","first_air_date":"2011-04-17","number_of_episodes":73,"number_of_seasons":8,"status":"Ended","vote_average":8.4,"poster_path":"/got.jpg"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prov := NewTMDBProvider(tmdb.NewClientWithBaseURL(srv.URL, srv.URL+"/img", srv.Client()))
	if !prov.SupportsOnlineSearch() || !prov.RequiresAPIKey() {
		t.Fatal("expected SupportsOnlineSearch && RequiresAPIKey")
	}
	if got := prov.CleanSearchTerm("Inception (2010).mkv"); got != "Inception (2010)" {
		t.Fatalf("CleanSearchTerm = %q, want Inception (2010)", got)
	}

	cands, err := prov.Search(context.Background(), model.MediaTypeSeries, "Game of Thrones", "key123")
	if err != nil || len(cands) != 1 || cands[0].Format != "Serie" || cands[0].ExternalID != "1399" {
		t.Fatalf("Search series failed: %+v err=%v", cands, err)
	}

	meta, err := prov.FetchByExternalID(context.Background(), model.MediaTypeSeries, "https://www.themoviedb.org/tv/1399-game-of-thrones", "key123")
	if err != nil || meta.Title != "Game of Thrones" || meta.UnitCount != 73 {
		t.Fatalf("FetchByExternalID failed: %+v err=%v", meta, err)
	}
}
