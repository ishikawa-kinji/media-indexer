package provider

import (
	"sort"
	"strings"
	"sync"

	"media-indexer/internal/model"
)

// Registry holds all registered MetadataProvider implementations keyed by ID.
type Registry struct {
	mu        sync.RWMutex
	providers map[string]MetadataProvider
}

// NewRegistry creates a Registry pre-populated with any supplied providers.
func NewRegistry(initial ...MetadataProvider) *Registry {
	reg := &Registry{
		providers: make(map[string]MetadataProvider),
	}
	for _, p := range initial {
		reg.Register(p)
	}
	return reg
}

// Register adds or replaces a provider in the registry.
func (r *Registry) Register(p MetadataProvider) {
	if p == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[strings.ToLower(strings.TrimSpace(p.ID()))] = p
}

// Get retrieves a provider by ID (case-insensitive).
func (r *Registry) Get(id string) (MetadataProvider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[strings.ToLower(strings.TrimSpace(id))]
	return p, ok
}

// List returns all registered providers sorted by DisplayName.
func (r *Registry) List() []MetadataProvider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]MetadataProvider, 0, len(r.providers))
	for _, p := range r.providers {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].DisplayName()) < strings.ToLower(out[j].DisplayName())
	})
	return out
}

// ListForType returns all registered providers supporting mediaType.
func (r *Registry) ListForType(mediaType model.MediaType) []MetadataProvider {
	all := r.List()
	var out []MetadataProvider
	for _, p := range all {
		for _, t := range p.SupportedTypes() {
			if t == mediaType {
				out = append(out, p)
				break
			}
		}
	}
	return out
}
