package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/source-asia/backend-assignment/internal/ratelimit"
)

const maxRequestBodyBytes = 1 << 20 // 1 MiB — generous for arbitrary payloads.

type part1 struct {
	limiter *ratelimit.Limiter
}

// requestPayload matches the brief's input shape exactly.
// json.RawMessage preserves the user's `payload` byte-for-byte so we don't
// silently coerce numbers or reorder keys.
type requestPayload struct {
	UserID  string          `json:"user_id"`
	Payload json.RawMessage `json:"payload"`
}

// acceptedResponse is the success body for POST /request.
type acceptedResponse struct {
	Accepted         bool   `json:"accepted"`
	UserID           string `json:"user_id"`
	AcceptedInWindow int    `json:"accepted_in_current_window"`
	Limit            int    `json:"limit"`
	WindowSeconds    int    `json:"window_seconds"`
	Message          string `json:"message"`
}

func (p *part1) handleRequest(w http.ResponseWriter, r *http.Request) {
	// Defense in depth: cap the body so a misbehaving client can't OOM us.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	var body requestPayload
	if err := dec.Decode(&body); err != nil {
		// Distinguish empty body from malformed JSON so the message is useful.
		if errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid_json", "request body is empty")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON: "+err.Error())
		return
	}
	// Reject trailing garbage like `{...}{...}`.
	if dec.More() {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must contain a single JSON object")
		return
	}

	userID := strings.TrimSpace(body.UserID)
	if userID == "" {
		writeError(w, http.StatusBadRequest, "invalid_user_id", "user_id is required and must be a non-empty string")
		return
	}
	if len(userID) > 256 {
		writeError(w, http.StatusBadRequest, "invalid_user_id", "user_id must be 256 characters or fewer")
		return
	}
	if len(body.Payload) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_payload", "payload is required (any JSON value is accepted)")
		return
	}

	decision := p.limiter.TryAccept(userID)
	if !decision.Accepted {
		w.Header().Set("Retry-After", strconv.Itoa(decision.RetryAfterSeconds))
		writeJSON(w, http.StatusTooManyRequests, errorBody{
			Error:   "rate_limited",
			Message: decision.Reason,
			Hint:    "retry after the Retry-After header (seconds) has elapsed",
			Details: map[string]any{
				"user_id":                     userID,
				"limit":                       p.limiter.Limit(),
				"window_seconds":              int(p.limiter.Window().Seconds()),
				"accepted_in_current_window":  decision.AcceptedInWindow,
				"retry_after_seconds":         decision.RetryAfterSeconds,
			},
		})
		return
	}

	writeJSON(w, http.StatusCreated, acceptedResponse{
		Accepted:         true,
		UserID:           userID,
		AcceptedInWindow: decision.AcceptedInWindow,
		Limit:            p.limiter.Limit(),
		WindowSeconds:    int(p.limiter.Window().Seconds()),
		Message:          "request accepted",
	})
}

// statsResponse is the GET /stats body. We include `users` keyed by user_id
// for fast lookup, plus a totals block for convenience.
type statsResponse struct {
	Limit         int                                     `json:"limit"`
	WindowSeconds int                                     `json:"window_seconds"`
	Strategy      string                                  `json:"strategy"`
	Users         map[string]userStatsView                `json:"users"`
	Totals        struct {
		AcceptedInWindow int `json:"accepted_in_current_window"`
		RejectedTotal    int `json:"rejected_total_cumulative"`
		AcceptedTotal    int `json:"accepted_total_cumulative"`
		UserCount        int `json:"user_count"`
	} `json:"totals"`
}

type userStatsView struct {
	AcceptedInWindow int `json:"accepted_in_current_window"`
	RejectedTotal    int `json:"rejected_total_cumulative"`
	AcceptedTotal    int `json:"accepted_total_cumulative"`
}

func (p *part1) handleStats(w http.ResponseWriter, r *http.Request) {
	// Optional ?user_id=... filter — useful when scripting tests.
	if uid := strings.TrimSpace(r.URL.Query().Get("user_id")); uid != "" {
		s, ok := p.limiter.StatsFor(uid)
		if !ok {
			writeJSON(w, http.StatusOK, statsResponse{
				Limit:         p.limiter.Limit(),
				WindowSeconds: int(p.limiter.Window().Seconds()),
				Strategy:      "rolling_window",
				Users:         map[string]userStatsView{},
			})
			return
		}
		resp := statsResponse{
			Limit:         p.limiter.Limit(),
			WindowSeconds: int(p.limiter.Window().Seconds()),
			Strategy:      "rolling_window",
			Users: map[string]userStatsView{
				uid: {
					AcceptedInWindow: s.AcceptedInWindow,
					RejectedTotal:    s.RejectedTotal,
					AcceptedTotal:    s.AcceptedTotal,
				},
			},
		}
		resp.Totals.AcceptedInWindow = s.AcceptedInWindow
		resp.Totals.RejectedTotal = s.RejectedTotal
		resp.Totals.AcceptedTotal = s.AcceptedTotal
		resp.Totals.UserCount = 1
		writeJSON(w, http.StatusOK, resp)
		return
	}

	all := p.limiter.Stats()
	resp := statsResponse{
		Limit:         p.limiter.Limit(),
		WindowSeconds: int(p.limiter.Window().Seconds()),
		Strategy:      "rolling_window",
		Users:         make(map[string]userStatsView, len(all)),
	}
	for _, s := range all {
		resp.Users[s.UserID] = userStatsView{
			AcceptedInWindow: s.AcceptedInWindow,
			RejectedTotal:    s.RejectedTotal,
			AcceptedTotal:    s.AcceptedTotal,
		}
		resp.Totals.AcceptedInWindow += s.AcceptedInWindow
		resp.Totals.RejectedTotal += s.RejectedTotal
		resp.Totals.AcceptedTotal += s.AcceptedTotal
	}
	resp.Totals.UserCount = len(all)
	writeJSON(w, http.StatusOK, resp)
}
