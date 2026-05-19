package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/source-asia/backend-assignment/internal/products"
)

const (
	defaultListLimit = 20
	maxListLimit     = 100
)

type part2 struct {
	store *products.Store
}

// --- POST /products -----------------------------------------------------

type createProductBody struct {
	Name      string   `json:"name"`
	SKU       string   `json:"sku"`
	ImageURLs []string `json:"image_urls"`
	VideoURLs []string `json:"video_urls"`
}

func (p *part2) handleCreateProduct(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	var body createProductBody
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid_json", "request body is empty")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON: "+err.Error())
		return
	}
	if dec.More() {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must contain a single JSON object")
		return
	}

	ve := &validationError{}
	name := validateName(body.Name, ve)
	sku := validateSKU(body.SKU, ve)
	imgs := validateURLs("image_urls", body.ImageURLs, ve)
	vids := validateURLs("video_urls", body.VideoURLs, ve)

	if !ve.ok() {
		writeJSON(w, http.StatusBadRequest, errorBody{
			Error:   "validation_failed",
			Message: ve.Error(),
			Details: ve.fields,
		})
		return
	}

	created, err := p.store.Create(products.CreateInput{
		Name: name, SKU: sku, ImageURLs: imgs, VideoURLs: vids,
	})
	if err != nil {
		if errors.Is(err, products.ErrDuplicateSKU) {
			writeError(w, http.StatusConflict, "duplicate_sku",
				"a product with this sku already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// --- GET /products ------------------------------------------------------

func (p *part2) handleListProducts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	limit := defaultListLimit
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid_query",
				"limit must be a non-negative integer")
			return
		}
		if n > maxListLimit {
			n = maxListLimit
		}
		limit = n
	}

	offset := 0
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "invalid_query",
				"offset must be a non-negative integer")
			return
		}
		offset = n
	}

	writeJSON(w, http.StatusOK, p.store.List(limit, offset))
}

// --- GET /products/{id} -------------------------------------------------

func (p *part2) handleGetProduct(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_path", "product id is required")
		return
	}
	d, err := p.store.Get(id)
	if err != nil {
		if errors.Is(err, products.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "no product with that id")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// --- POST /products/{id}/media ------------------------------------------

type appendMediaBody struct {
	ImageURLs []string `json:"image_urls"`
	VideoURLs []string `json:"video_urls"`
}

func (p *part2) handleAppendMedia(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_path", "product id is required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	var body appendMediaBody
	if err := dec.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid_json", "request body is empty")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON: "+err.Error())
		return
	}
	if dec.More() {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must contain a single JSON object")
		return
	}

	if len(body.ImageURLs) == 0 && len(body.VideoURLs) == 0 {
		writeError(w, http.StatusBadRequest, "empty_body",
			"at least one of image_urls or video_urls must be provided and non-empty")
		return
	}

	ve := &validationError{}
	imgs := validateURLs("image_urls", body.ImageURLs, ve)
	vids := validateURLs("video_urls", body.VideoURLs, ve)
	if !ve.ok() {
		writeJSON(w, http.StatusBadRequest, errorBody{
			Error:   "validation_failed",
			Message: ve.Error(),
			Details: ve.fields,
		})
		return
	}

	d, err := p.store.AppendMedia(id, imgs, vids)
	if err != nil {
		if errors.Is(err, products.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "no product with that id")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, d)
}
