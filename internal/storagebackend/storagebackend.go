// Package storagebackend holds the identity and metadata of each storage
// backend, and the registry that callers use to get a backend.
package storagebackend

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/google/uuid"

	"github.com/amagioss/opentams/internal/config"
)

// Store type and tag names of a backend (BR-SB-10).
const (
	StoreTypeHTTPObjectStore = "http_object_store"
	TagStoreName             = "_opentams_store_name"
	TagEndpointURL           = "_opentams_endpoint_url"
)

// IDSource says how the effective ID was made (BR-SB-01, BR-SB-07).
type IDSource string

// Values of IDSource.
const (
	IDSourceDerived  IDSource = "derived"
	IDSourceOverride IDSource = "OPENTAMS_OBJECT_STORE_ID"
)

var idNamespace = uuid.MustParse("6ba7b810-9dad-11d1-80b4-00c04fd430c8")

// EffectiveID implements BR-SB-01. endpoint is the normalised endpoint
// (BR-SB-04), or "" when OBJECT_STORE_ENDPOINT is not set. override is
// already valid (config.Load checks BR-SB-02).
func EffectiveID(override, endpoint, bucket string) (string, IDSource) {
	if override != "" {
		return override, IDSourceOverride
	}
	return uuid.NewSHA1(idNamespace, []byte(endpoint+"/"+bucket)).String(), IDSourceDerived
}

// URLs is the URL surface of one backend.
type URLs interface {
	ObjectURL(objectID string) string
	PresignGetURL(ctx context.Context, objectID string) (string, error)
	PresignPutURL(ctx context.Context, objectID, contentType string) (string, error)
}

// Backend is one storage backend. The values do not change after
// FromConfig returns.
type Backend struct {
	ID           string
	IDSource     IDSource
	Label        string
	Provider     string
	Region       string
	StoreProduct string
	StoreType    string
	Tags         map[string]string
	URLs         URLs
}

// Registry holds the backends by ID and the default ID. It is safe for
// concurrent use, because no method changes it after NewRegistry.
type Registry struct {
	byID      map[string]*Backend
	ordered   []*Backend
	defaultID string
}

// NewRegistry returns an error if def is nil, if a backend has an empty
// ID or nil URLs, or if two backends have the same ID.
func NewRegistry(def *Backend, others ...*Backend) (*Registry, error) {
	if def == nil {
		return nil, errors.New("storagebackend: default backend is nil")
	}
	r := &Registry{
		byID:      make(map[string]*Backend, 1+len(others)),
		defaultID: def.ID,
	}
	for _, b := range append([]*Backend{def}, others...) {
		if b == nil {
			return nil, errors.New("storagebackend: backend is nil")
		}
		if b.ID == "" {
			return nil, errors.New("storagebackend: backend has an empty ID")
		}
		if b.URLs == nil {
			return nil, fmt.Errorf("storagebackend: backend %q has nil URLs", b.ID)
		}
		if _, dup := r.byID[b.ID]; dup {
			return nil, fmt.Errorf("storagebackend: duplicate backend ID %q", b.ID)
		}
		r.byID[b.ID] = b
		r.ordered = append(r.ordered, b)
	}
	sort.Slice(r.ordered, func(i, j int) bool { return r.ordered[i].ID < r.ordered[j].ID })
	return r, nil
}

// Default returns the default backend.
func (r *Registry) Default() *Backend { return r.byID[r.defaultID] }

// Lookup returns the backend with the given ID.
func (r *Registry) Lookup(id string) (*Backend, bool) {
	b, ok := r.byID[id]
	return b, ok
}

// All returns the backends sorted by ID. The caller must not change the slice.
func (r *Registry) All() []*Backend { return r.ordered }

// IsDefault reports whether id is the ID of the default backend.
func (r *Registry) IsDefault(id string) bool { return id == r.defaultID }

// FromConfig builds the registry of this change: one backend, which is
// the default. cfg must come from config.Load.
func FromConfig(cfg *config.Config, urls URLs) (*Registry, error) {
	id, src := EffectiveID(cfg.ObjectStoreID, cfg.ObjectStoreEndpoint, cfg.ObjectStoreBucket)
	tags := map[string]string{TagStoreName: cfg.ObjectStoreBucket}
	if cfg.ObjectStoreEndpoint != "" {
		tags[TagEndpointURL] = cfg.ObjectStoreEndpoint
	}
	b := &Backend{
		ID:           id,
		IDSource:     src,
		Label:        cfg.StorageBackendProvider + "." + cfg.ObjectStoreRegion + ":" + cfg.StorageBackendProduct + ":opentams",
		Provider:     cfg.StorageBackendProvider,
		Region:       cfg.ObjectStoreRegion,
		StoreProduct: cfg.StorageBackendProduct,
		StoreType:    StoreTypeHTTPObjectStore,
		Tags:         tags,
		URLs:         urls,
	}
	return NewRegistry(b)
}
