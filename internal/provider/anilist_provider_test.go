package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"media-indexer/internal/anilist"
	"media-indexer/internal/model"
)

func TestRegistryAndAniListProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		if _, ok := req.Variables["search"]; ok {
			_, _ = w.Write([]byte(`{"data":{"Page":{"media":[{"id":154587,"title":{"romaji":"Sousou no Frieren","english":"Frieren"},"format":"TV","episodes":28,"seasonYear":2023}]}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"Media":{"id":154587,"title":{"romaji":"Sousou no Frieren","english":"Frieren"},"episodes":28,"genres":["Adventure"]}}}`))
	}))
	defer srv.Close()

	client := anilist.NewClient()
	client.BaseURL = srv.URL

	ap := NewAniListProvider(client)
	reg := NewRegistry(ap)

	gotProvider, ok := reg.Get("ANILIST")
	if !ok || gotProvider.ID() != "anilist" {
		t.Fatalf("expected to resolve AniList provider from registry")
	}
	if len(reg.ListForType(model.MediaTypeAnime)) != 1 || len(reg.ListForType(model.MediaTypeGame)) != 0 {
		t.Fatalf("unexpected ListForType results")
	}

	cands, err := ap.Search(context.Background(), model.MediaTypeAnime, "Frieren", "")
	if err != nil || len(cands) != 1 || cands[0].ExternalID != "154587" {
		t.Fatalf("Search failed: cands=%+v err=%v", cands, err)
	}

	meta, err := ap.FetchByExternalID(context.Background(), model.MediaTypeAnime, "https://anilist.co/anime/154587/frieren", "")
	if err != nil || meta.ExternalID != "154587" || len(meta.MetaItems) != 1 {
		t.Fatalf("FetchByExternalID failed: meta=%+v err=%v", meta, err)
	}
}
