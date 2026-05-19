// Package products is the in-memory product catalog used by Part 2.
//
// Data model (see README for the full discussion):
//
//   - Summary{ID, Name, SKU, ImageCount, VideoCount, ThumbnailURL, CreatedAt}
//     is the lightweight record returned by GET /products. It contains only
//     counts and a single thumbnail URL — never the full media arrays.
//
//   - Media{ImageURLs, VideoURLs} holds the full URL slices and lives in a
//     separate map keyed by product ID. It is only touched by GET /products/{id}
//     and POST /products/{id}/media. That is what makes the list endpoint cheap
//     no matter how many URLs we accumulate.
//
//   - order is the insertion-ordered list of product IDs used to paginate
//     deterministically with limit/offset.
//
// Concurrency: a single RWMutex guards all three structures. Reads (list,
// detail) take RLock; writes (create, append media) take Lock. This is
// sufficient for the assignment's scale; for production we'd shard by ID
// or move behind PostgreSQL.
package products

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Common errors so handlers can map to HTTP status codes.
var (
	ErrDuplicateSKU = errors.New("duplicate sku")
	ErrNotFound     = errors.New("product not found")
)

// Summary is the lightweight record kept "hot" so list queries stay fast.
type Summary struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	SKU          string    `json:"sku"`
	ImageCount   int       `json:"image_count"`
	VideoCount   int       `json:"video_count"`
	ThumbnailURL string    `json:"thumbnail_url,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// Media holds the full media URL arrays. Separate from Summary so the list
// endpoint never has to read or serialize them.
type Media struct {
	ImageURLs []string `json:"image_urls"`
	VideoURLs []string `json:"video_urls"`
}

// Detail is what GET /products/{id} returns: the summary fields plus full media.
type Detail struct {
	Summary
	ImageURLs []string `json:"image_urls"`
	VideoURLs []string `json:"video_urls"`
}

// Store is the in-memory catalog.
type Store struct {
	mu       sync.RWMutex
	products map[string]*Summary // id -> hot record
	media    map[string]*Media   // id -> cold record
	skuIndex map[string]string   // sku -> id (for duplicate detection)
	order    []string            // insertion-ordered ids (pagination)
}

// NewStore constructs an empty store.
func NewStore() *Store {
	return &Store{
		products: make(map[string]*Summary),
		media:    make(map[string]*Media),
		skuIndex: make(map[string]string),
	}
}

// newID generates a short, opaque product ID. We avoid auto-incrementing
// integers so IDs don't leak our catalog size.
func newID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand can fail on broken systems; fall back to time-based.
		return fmt.Sprintf("p_%d", time.Now().UnixNano())
	}
	return "p_" + hex.EncodeToString(b[:])
}

// CreateInput is the validated payload for Create.
type CreateInput struct {
	Name      string
	SKU       string
	ImageURLs []string
	VideoURLs []string
}

// Create inserts a new product. Returns ErrDuplicateSKU on conflict.
func (s *Store) Create(in CreateInput) (Detail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, dup := s.skuIndex[in.SKU]; dup {
		return Detail{}, ErrDuplicateSKU
	}

	id := newID()
	now := time.Now().UTC()

	// Defensive copies so the caller can't mutate our internal slices.
	imgs := append([]string(nil), in.ImageURLs...)
	vids := append([]string(nil), in.VideoURLs...)

	sum := &Summary{
		ID:         id,
		Name:       in.Name,
		SKU:        in.SKU,
		ImageCount: len(imgs),
		VideoCount: len(vids),
		CreatedAt:  now,
	}
	if len(imgs) > 0 {
		sum.ThumbnailURL = imgs[0]
	}

	s.products[id] = sum
	s.media[id] = &Media{ImageURLs: imgs, VideoURLs: vids}
	s.skuIndex[in.SKU] = id
	s.order = append(s.order, id)

	return Detail{
		Summary:   *sum,
		ImageURLs: imgs,
		VideoURLs: vids,
	}, nil
}

// ListResult bundles a page of summaries with total count for pagination metadata.
type ListResult struct {
	Items  []Summary `json:"items"`
	Total  int       `json:"total"`
	Limit  int       `json:"limit"`
	Offset int       `json:"offset"`
}

// List returns a page of product summaries. Newest-first ordering — we
// walk `order` in reverse so freshly created products surface immediately.
// Crucially, this method NEVER touches s.media: it only reads the small
// Summary records, so 1k products * 10 URLs each is the same cost as 1k
// products * 0 URLs.
func (s *Store) List(limit, offset int) ListResult {
	s.mu.RLock()
	defer s.mu.RUnlock()

	total := len(s.order)
	if offset >= total || limit <= 0 {
		return ListResult{Items: []Summary{}, Total: total, Limit: limit, Offset: offset}
	}

	// Reverse-iterate: newest first.
	end := total - offset
	start := end - limit
	if start < 0 {
		start = 0
	}

	items := make([]Summary, 0, end-start)
	for i := end - 1; i >= start; i-- {
		id := s.order[i]
		if sum, ok := s.products[id]; ok {
			items = append(items, *sum) // value copy — Summary has no pointers
		}
	}
	return ListResult{Items: items, Total: total, Limit: limit, Offset: offset}
}

// Get returns the full detail record for a product.
func (s *Store) Get(id string) (Detail, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sum, ok := s.products[id]
	if !ok {
		return Detail{}, ErrNotFound
	}
	m := s.media[id]
	imgs := append([]string(nil), m.ImageURLs...)
	vids := append([]string(nil), m.VideoURLs...)
	return Detail{Summary: *sum, ImageURLs: imgs, VideoURLs: vids}, nil
}

// AppendMedia appends URLs to an existing product, updates counts, and
// sets the thumbnail if none was set yet.
func (s *Store) AppendMedia(id string, images, videos []string) (Detail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sum, ok := s.products[id]
	if !ok {
		return Detail{}, ErrNotFound
	}
	m := s.media[id]

	if len(images) > 0 {
		m.ImageURLs = append(m.ImageURLs, images...)
		sum.ImageCount = len(m.ImageURLs)
		if sum.ThumbnailURL == "" {
			sum.ThumbnailURL = m.ImageURLs[0]
		}
	}
	if len(videos) > 0 {
		m.VideoURLs = append(m.VideoURLs, videos...)
		sum.VideoCount = len(m.VideoURLs)
	}

	imgs := append([]string(nil), m.ImageURLs...)
	vids := append([]string(nil), m.VideoURLs...)
	return Detail{Summary: *sum, ImageURLs: imgs, VideoURLs: vids}, nil
}
