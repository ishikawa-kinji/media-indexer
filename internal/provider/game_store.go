package provider

import (
	"context"
	"sort"
	"sync"

	"media-indexer/internal/model"
)

// StoreGameEntry represents a game entry discovered via an external online game store API
// (such as Steam, GOG, or itch.io) rather than a local NAS folder scan.
type StoreGameEntry struct {
	StoreID     string
	ExternalID  string
	Title       string
	InstallURI  string
	LaunchURI   string
	StoreWebURL string
	CoverURL    string
	Metadata    *model.MediaMetadata
}

// GameStoreProvider is the symbolic extension interface for online game storefronts
// (Steam, GOG, itch.io, ...), kept intentionally separate from folder-oriented MetadataProvider sources.
type GameStoreProvider interface {
	ID() string
	DisplayName() string
	RequiresCredentials() bool
	FetchOwnedGames(ctx context.Context, settings map[string]string) ([]StoreGameEntry, error)
	BuildInstallURI(externalID string) string
	BuildLaunchURI(externalID string) string
	SupportsClientInstallDetection() bool
}

// GameStoreRegistry holds registered online GameStoreProvider implementations keyed by ID.
type GameStoreRegistry struct {
	mu     sync.RWMutex
	stores map[string]GameStoreProvider
}

// NewGameStoreRegistry builds a registry containing the supplied GameStoreProvider instances.
func NewGameStoreRegistry(providers ...GameStoreProvider) *GameStoreRegistry {
	reg := &GameStoreRegistry{stores: make(map[string]GameStoreProvider, len(providers))}
	for _, p := range providers {
		if p != nil && p.ID() != "" {
			reg.stores[p.ID()] = p
		}
	}
	return reg
}

// Get retrieves a registered store provider by ID.
func (r *GameStoreRegistry) Get(id string) (GameStoreProvider, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.stores[id]
	return p, ok
}

// List returns all registered store providers sorted by ID.
func (r *GameStoreRegistry) List() []GameStoreProvider {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]GameStoreProvider, 0, len(r.stores))
	for _, p := range r.stores {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID() < out[j].ID()
	})
	return out
}
