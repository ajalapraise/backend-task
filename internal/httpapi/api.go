// Package httpapi wires the HTTP routes and shared helpers (JSON I/O,
// logging, error responses).
package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/source-asia/backend-assignment/internal/products"
	"github.com/source-asia/backend-assignment/internal/ratelimit"
)

// Register attaches all routes for Part 1 and Part 2 to the given mux.
func Register(mux *http.ServeMux, limiter *ratelimit.Limiter, store *products.Store) {
	p1 := part1{limiter: limiter}
	p2 := part2{store: store}

	// Part 1 — rate-limited request API.
	mux.HandleFunc("POST /request", p1.handleRequest)
	mux.HandleFunc("GET /stats", p1.handleStats)

	// Part 2 — product catalog with media.
	mux.HandleFunc("POST /products", p2.handleCreateProduct)
	mux.HandleFunc("GET /products", p2.handleListProducts)
	mux.HandleFunc("GET /products/{id}", p2.handleGetProduct)
	mux.HandleFunc("POST /products/{id}/media", p2.handleAppendMedia)

	// Liveness probe.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
}

// writeJSON encodes v as JSON with the given status. We use this everywhere
// instead of json.NewEncoder directly so headers + status are consistent.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// Headers are already flushed; just log.
		log.Printf("writeJSON encode error: %v", err)
	}
}

// errorBody is the uniform error envelope for all 4xx/5xx responses.
type errorBody struct {
	Error   string `json:"error"`             // short machine-friendly code
	Message string `json:"message"`           // human-readable detail
	Hint    string `json:"hint,omitempty"`    // optional suggestion
	Details any    `json:"details,omitempty"` // optional structured info
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorBody{Error: code, Message: msg})
}

// statusRecorder lets the logging middleware see the status code that the
// handler wrote, even though net/http doesn't expose it directly.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// LoggingMiddleware emits a single log line per request with method, path,
// status, and latency. Tiny but invaluable when debugging the rate limiter
// in practice.
func LoggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.RequestURI(), rec.status, time.Since(start))
	})
}
