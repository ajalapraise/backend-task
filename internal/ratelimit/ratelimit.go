// Package ratelimit implements an in-memory, per-user, rolling-window
// rate limiter that is safe for concurrent use.
//
// Algorithm: for each user we keep a deque of timestamps of accepted
// requests within the active window (default 60s). On each call we drop
// timestamps older than now-window, then accept iff len < limit. This is
// a true rolling window (not a clock-aligned fixed bucket).
//
// Concurrency: a top-level RWMutex guards the users map; each user has its
// own mutex so concurrent requests for different users never contend, and
// concurrent requests for the same user are serialized just long enough
// to update the deque. The "two-level locking" pattern keeps fast users
// fast and still gives strict correctness under contention.
package ratelimit

import (
	"sync"
	"time"
)

// Decision is the outcome of a TryAccept call.
type Decision struct {
	Accepted          bool
	AcceptedInWindow  int    // current count after the decision (0..Limit)
	RetryAfterSeconds int    // hint when Accepted == false; 0 when accepted
	Reason            string // populated when Accepted == false
}

// UserStats is what GET /stats returns per user.
type UserStats struct {
	UserID           string `json:"user_id"`
	AcceptedInWindow int    `json:"accepted_in_current_window"`
	RejectedTotal    int    `json:"rejected_total_cumulative"`
	AcceptedTotal    int    `json:"accepted_total_cumulative"`
}

type userState struct {
	mu sync.Mutex
	// accepted holds timestamps of accepted requests still inside the window.
	// We keep it as a slice used as a FIFO; we trim from the front during
	// each call so the slice never grows beyond ~limit entries in steady state.
	accepted      []time.Time
	rejectedTotal int
	acceptedTotal int
}

// Limiter is the per-user rolling-window limiter.
type Limiter struct {
	mu     sync.RWMutex
	users  map[string]*userState
	limit  int
	window time.Duration
	// now is injected for testing.
	now func() time.Time
}

// New returns a Limiter that accepts at most `limit` requests per user per
// rolling `window`.
func New(limit int, window time.Duration) *Limiter {
	if limit <= 0 {
		panic("ratelimit: limit must be > 0")
	}
	if window <= 0 {
		panic("ratelimit: window must be > 0")
	}
	return &Limiter{
		users:  make(map[string]*userState),
		limit:  limit,
		window: window,
		now:    time.Now,
	}
}

// Limit returns the configured request budget per window.
func (l *Limiter) Limit() int { return l.limit }

// Window returns the configured rolling window length.
func (l *Limiter) Window() time.Duration { return l.window }

// getOrCreate fetches the user's state, creating it on first use.
// Uses RWMutex for cheap reads in the steady state; falls back to a write
// lock only when a brand-new user shows up.
func (l *Limiter) getOrCreate(userID string) *userState {
	l.mu.RLock()
	u, ok := l.users[userID]
	l.mu.RUnlock()
	if ok {
		return u
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if u, ok = l.users[userID]; ok {
		return u
	}
	u = &userState{accepted: make([]time.Time, 0, l.limit)}
	l.users[userID] = u
	return u
}

// trim removes timestamps that have fallen out of the rolling window.
// Caller must hold u.mu.
func (u *userState) trim(cutoff time.Time) {
	// Timestamps are appended in order, so we can advance a single index.
	i := 0
	for i < len(u.accepted) && u.accepted[i].Before(cutoff) {
		i++
	}
	if i > 0 {
		// Compact in place; cheap since len is at most ~limit in steady state.
		u.accepted = append(u.accepted[:0], u.accepted[i:]...)
	}
}

// TryAccept decides a single request. Concurrency-safe.
func (l *Limiter) TryAccept(userID string) Decision {
	u := l.getOrCreate(userID)
	now := l.now()
	cutoff := now.Add(-l.window)

	u.mu.Lock()
	defer u.mu.Unlock()

	u.trim(cutoff)

	if len(u.accepted) >= l.limit {
		u.rejectedTotal++
		// Retry-After hint: when the oldest in-window timestamp expires.
		retry := int((u.accepted[0].Add(l.window).Sub(now)).Seconds())
		if retry < 1 {
			retry = 1
		}
		return Decision{
			Accepted:          false,
			AcceptedInWindow:  len(u.accepted),
			RetryAfterSeconds: retry,
			Reason:            "rate limit exceeded: 5 requests per 60s per user_id",
		}
	}

	u.accepted = append(u.accepted, now)
	u.acceptedTotal++
	return Decision{
		Accepted:         true,
		AcceptedInWindow: len(u.accepted),
	}
}

// Stats returns a point-in-time snapshot of all users.
// `accepted_in_current_window` is computed against `now`, so cooled-off
// timestamps are not counted.
func (l *Limiter) Stats() []UserStats {
	now := l.now()
	cutoff := now.Add(-l.window)

	// Take a snapshot of user pointers under a read lock, then release it
	// before locking each user — avoids holding the global lock while we
	// do per-user work.
	l.mu.RLock()
	ids := make([]string, 0, len(l.users))
	states := make([]*userState, 0, len(l.users))
	for id, u := range l.users {
		ids = append(ids, id)
		states = append(states, u)
	}
	l.mu.RUnlock()

	out := make([]UserStats, 0, len(ids))
	for i, u := range states {
		u.mu.Lock()
		u.trim(cutoff)
		out = append(out, UserStats{
			UserID:           ids[i],
			AcceptedInWindow: len(u.accepted),
			RejectedTotal:    u.rejectedTotal,
			AcceptedTotal:    u.acceptedTotal,
		})
		u.mu.Unlock()
	}
	return out
}

// StatsFor returns a single user's stats. Returns (zero, false) if the
// user has never made a request.
func (l *Limiter) StatsFor(userID string) (UserStats, bool) {
	l.mu.RLock()
	u, ok := l.users[userID]
	l.mu.RUnlock()
	if !ok {
		return UserStats{}, false
	}
	now := l.now()
	cutoff := now.Add(-l.window)

	u.mu.Lock()
	defer u.mu.Unlock()
	u.trim(cutoff)
	return UserStats{
		UserID:           userID,
		AcceptedInWindow: len(u.accepted),
		RejectedTotal:    u.rejectedTotal,
		AcceptedTotal:    u.acceptedTotal,
	}, true
}
