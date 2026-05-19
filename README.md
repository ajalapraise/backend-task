# Source Asia — Backend Assignment

Single Go HTTP service that serves both required parts:

- **Part 1** — rate-limited request API (`POST /request`, `GET /stats`)
- **Part 2** — product catalog with media (`POST /products`, `GET /products`, `GET /products/{id}`, `POST /products/{id}/media`)

Everything is in-memory (no DB), runs as one binary on one port, and is concurrency-safe.

---

## Run

Requires **Go 1.22+** (uses `http.ServeMux` method-prefixed routing and `r.PathValue`).

```bash
git clone <https://github.com/ajalapraise/backend-task.git>
cd backend-assignment
go run .            # listens on :8080 by default
# or, override the port:
ADDR=:9090 go run .
```

A liveness probe is exposed at `GET /healthz`.

---

## Part 1 — Rate-limited API

### `POST /request`

Request body:

```json
{
  "user_id": "alice",
  "payload": { "anything": "any JSON value works here" }
}
```

| Status                  | When                                                                                                                  |
| ----------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `201 Created`           | Request was accepted. (Chose 201 because each accepted request creates a new logical event in the limiter's history.) |
| `400 Bad Request`       | Invalid JSON / missing or empty `user_id` / missing `payload` / unknown fields / trailing data                        |
| `429 Too Many Requests` | User exceeded 5 accepts in the current rolling 60-second window. Sets `Retry-After` header (seconds).                 |

Success body:

```json
{
  "accepted": true,
  "user_id": "alice",
  "accepted_in_current_window": 3,
  "limit": 5,
  "window_seconds": 60,
  "message": "request accepted"
}
```

Error body (all 4xx/5xx use the same envelope):

```json
{
  "error": "rate_limited",
  "message": "rate limit exceeded: 5 requests per 60s per user_id",
  "hint": "retry after the Retry-After header (seconds) has elapsed",
  "details": {
    "user_id": "alice",
    "limit": 5,
    "window_seconds": 60,
    "accepted_in_current_window": 5,
    "retry_after_seconds": 47
  }
}
```

### `GET /stats`

Returns per-user statistics. Pass `?user_id=alice` to filter to one user.

Response schema:

```json
{
  "limit": 5,
  "window_seconds": 60,
  "strategy": "rolling_window",
  "users": {
    "alice": {
      "accepted_in_current_window": 3,
      "rejected_total_cumulative": 7,
      "accepted_total_cumulative": 12
    }
  },
  "totals": {
    "accepted_in_current_window": 3,
    "rejected_total_cumulative": 7,
    "accepted_total_cumulative": 12,
    "user_count": 1
  }
}
```

- **`accepted_in_current_window`** — number of accepts whose timestamp falls inside the trailing 60-second window at the moment `/stats` is called. Naturally decays over time as old timestamps fall out.
- **`rejected_total_cumulative`** — total rejections for this user since process start. **Cumulative**, not per window, because the brief left this as a choice and cumulative is more useful for monitoring (you can graph it; you can't graph a value that resets).
- **`accepted_total_cumulative`** — total accepts since process start. Bonus field, handy for sanity checks.

### Rate-limiting design

**Strategy:** rolling 1-minute window. For each user we store a deque of timestamps of accepted requests; on each call we drop timestamps older than `now - 60s` and accept iff `len < 5`. This is strictly fairer than a clock-aligned fixed window (no boundary bursts) and is what most production rate limiters approximate.

**Concurrency:** two-level locking. An `RWMutex` guards the `map[user_id]*userState`; each `userState` has its own `sync.Mutex` for its deque + counters. This means:

- Requests for **different users never block each other** beyond a map read.
- Requests for the **same user** serialize just long enough to mutate the deque, so parallel calls cannot race past the cap. A burst of 100 concurrent requests for the same user will yield exactly 5 `201`s and 95 `429`s — no more, no less.

### curl examples

```bash
# Accepted
curl -i -X POST http://localhost:8080/request \
  -H 'Content-Type: application/json' \
  -d '{"user_id":"alice","payload":{"event":"signup"}}'

# Burst to trigger 429 (run 6 times in quick succession)
for i in 1 2 3 4 5 6; do
  curl -s -o /dev/null -w "%{http_code}\n" -X POST http://localhost:8080/request \
    -H 'Content-Type: application/json' \
    -d '{"user_id":"alice","payload":1}'
done
# expected: 201 201 201 201 201 429

# Concurrent burst (proves goroutine safety):
seq 1 20 | xargs -n1 -P20 -I{} curl -s -o /dev/null -w "%{http_code}\n" \
  -X POST http://localhost:8080/request \
  -H 'Content-Type: application/json' \
  -d '{"user_id":"bob","payload":{"n":{}}}'
# expected: exactly 5 occurrences of 201, the rest 429

# Bad input → 400
curl -i -X POST http://localhost:8080/request \
  -H 'Content-Type: application/json' -d '{"user_id":""}'

# Stats
curl -s http://localhost:8080/stats | jq
curl -s 'http://localhost:8080/stats?user_id=alice' | jq
```

---

## Part 2 — Product catalog

### Data model (the important bit)

Every product is stored as **two records in two separate maps**:

```
products map[id] -> Summary { id, name, sku, image_count, video_count, thumbnail_url, created_at }
media    map[id] -> Media   { image_urls [], video_urls [] }
```

Plus `skuIndex map[sku]id` (O(1) duplicate-SKU check) and `order []id` (insertion-ordered IDs for pagination).

`GET /products` walks `order` and reads only `Summary` records — it **never touches `media`**. So 1,000 products × 10 image URLs each = the same list-endpoint cost as 1,000 products with zero media. Detail (`GET /products/{id}`) joins the two maps on demand.

This is the in-memory analogue of "store the hot columns in a Postgres `products` table and the URL list in a `product_media` table; the list query only `SELECT`s from `products` plus the precomputed counts."

### Endpoints

#### `POST /products`

```json
{
  "name": "Widget A",
  "sku": "SKU-001",
  "image_urls": ["https://cdn.example.com/products/sku-001/img-1.jpg"],
  "video_urls": ["https://cdn.example.com/products/sku-001/demo.mp4"]
}
```

- **201 Created** with the full `Detail` object on success (server-assigned `id` included).
- **400 Bad Request** for validation failures — the body's `details` field lists each invalid field individually.
- **409 Conflict** if `sku` already exists. (Chose 409 over 400 because it precisely matches the semantic "you submitted a valid request but it conflicts with current state.")

#### `GET /products?limit=20&offset=0`

Paginated list of **summary** objects — no full media arrays. Newest-first.

```json
{
  "items": [
    {
      "id": "p_a1b2c3...",
      "name": "Widget A",
      "sku": "SKU-001",
      "image_count": 10,
      "video_count": 1,
      "thumbnail_url": "https://cdn.example.com/products/sku-001/img-1.jpg",
      "created_at": "2026-05-19T08:00:00Z"
    }
  ],
  "total": 1000,
  "limit": 20,
  "offset": 0
}
```

- **Defaults:** `limit=20`, `offset=0`.
- **Max `limit`:** `100` (silently clamped — easier on the client than rejecting). Document this in the client.
- **400** if `limit` or `offset` is not a non-negative integer.

#### `GET /products/{id}`

Full product detail — Summary fields plus full `image_urls` and `video_urls` arrays.

- **404 Not Found** for unknown id.

#### `POST /products/{id}/media`

Appends URLs to the existing product. Body must contain at least one non-empty array:

```json
{
  "image_urls": ["https://cdn.example.com/products/sku-001/img-11.jpg"],
  "video_urls": []
}
```

- **200 OK** with the updated `Detail` on success.
- **400 Bad Request** if both arrays are empty/missing, or any URL fails validation.
- **404 Not Found** for unknown id.

The thumbnail is set to the first image URL ever attached, and never automatically rotated by `POST .../media`.

### Validation rules (apply to both create and append)

| Field                                    | Rule                                                                    |
| ---------------------------------------- | ----------------------------------------------------------------------- |
| `name`                                   | required, non-empty after trim, ≤ 256 chars                             |
| `sku`                                    | required, non-empty after trim, ≤ 64 chars, unique                      |
| `image_urls[i]`, `video_urls[i]`         | `http://` or `https://` scheme, non-empty host, ≤ 2048 chars            |
| `image_urls`, `video_urls` (per request) | ≤ 20 URLs each                                                          |
| body                                     | unknown JSON fields are rejected; only one top-level JSON value allowed |

Validation errors return a single 400 with all field-level problems in `details`:

```json
{
  "error": "validation_failed",
  "message": "name: must be a non-empty string; image_urls[0]: must use http:// or https:// scheme",
  "details": [
    { "field": "name", "message": "must be a non-empty string" },
    {
      "field": "image_urls[0]",
      "message": "must use http:// or https:// scheme"
    }
  ]
}
```

### curl examples

```bash
# Create
curl -i -X POST http://localhost:8080/products \
  -H 'Content-Type: application/json' \
  -d '{
    "name":"Widget A",
    "sku":"SKU-001",
    "image_urls":["https://cdn.example.com/products/sku-001/img-1.jpg"],
    "video_urls":["https://cdn.example.com/products/sku-001/demo.mp4"]
  }'

# Duplicate SKU → 409
curl -i -X POST http://localhost:8080/products \
  -H 'Content-Type: application/json' \
  -d '{"name":"Dup","sku":"SKU-001"}'

# List
curl -s 'http://localhost:8080/products?limit=5' | jq

# Detail
curl -s http://localhost:8080/products/<id> | jq

# Append media
curl -i -X POST http://localhost:8080/products/<id>/media \
  -H 'Content-Type: application/json' \
  -d '{"image_urls":["https://cdn.example.com/extra.jpg"]}'

# Unknown id → 404
curl -i http://localhost:8080/products/p_doesnotexist

# Seed 1,000 products and prove list stays fast
./scripts/seed.sh
time curl -s 'http://localhost:8080/products?limit=20' > /dev/null
```

---

## Production limitations (honest list)

- **Single instance only.** All state lives in this process's memory; restart loses every product, every limiter counter, and every stats total. Two replicas behind a load balancer would diverge: a user could send 5 requests to each replica = 10 accepts/min instead of 5.
- **No persistence.** Even within a single replica, a crash mid-flight loses the in-flight product write. With Postgres the `Create` would be a single `INSERT` under a unique constraint on `sku`.
- **No auth, no TLS.** Public endpoints would need API keys / OAuth plus TLS termination at a reverse proxy.
- **No pagination cursor.** `limit/offset` is fine for the assignment but suffers from skew under concurrent writes (newly created products can shift offsets). For a real grid I'd use a keyset cursor (`created_at, id`).
- **Reverse-order list iteration** is O(limit) but `total` is `len(order)` — fine for the brief's 1,000-item target. Beyond that I'd maintain an explicit counter.

### What changes in production with PostgreSQL + a CDN

- **Schema:** `products(id, name, sku UNIQUE, image_count, video_count, thumbnail_url, created_at)` + `product_media(product_id, position, kind, url)` (kind ∈ {image, video}, indexed by `product_id`). `image_count` / `video_count` either kept on the `products` row and updated by trigger, or computed on demand with a small `COUNT(*) FILTER (...)` materialised view.
- **List query:** `SELECT id, name, sku, image_count, video_count, thumbnail_url, created_at FROM products ORDER BY created_at DESC, id DESC LIMIT $1 OFFSET $2` — never joins `product_media`. Add `(created_at DESC, id DESC)` index for keyset pagination.
- **Detail query:** one row from `products` + one ordered range scan from `product_media` keyed by `product_id`.
- **Rate limiter:** out-of-process (Redis sorted set per `user_id` with TTL = 60s; one `ZADD` + `ZREMRANGEBYSCORE` + `ZCARD` round trip per request, or use a Lua script for atomicity). This survives restarts and is shared across replicas.
- **Media URLs:** API still stores URL strings only. The CDN handles the actual bytes (upload via a separate signed-upload flow; the catalog API never accepts file uploads, just like the assignment requires).
- **Observability:** structured logs (already a single log line per request), `/metrics` Prometheus endpoint with histograms per route, a request-id middleware.

---

## How I tested locally

```bash
go run .                                              # in one terminal
./scripts/seed.sh                                     # in another (or N=200 ./scripts/seed.sh)
time curl -s 'http://localhost:8080/products?limit=20' > /dev/null
curl -s http://localhost:8080/stats | jq '.totals'
# Concurrent rate-limit burst:
seq 1 30 | xargs -n1 -P30 -I{} curl -s -o /dev/null -w "%{http_code}\n" \
  -X POST http://localhost:8080/request \
  -H 'Content-Type: application/json' -d '{"user_id":"alice","payload":1}' \
  | sort | uniq -c
# expected: 5  201 / 25  429
```

No automated tests are included (the brief said they're a plus, not required); the concurrent burst above is the most important behavioural check.

---

## Honest notes on completeness

- **Part 1:** complete. POST /request, GET /stats, rolling 60s/5 cap, concurrent-safe, JSON error envelope, 400/429 mapping, optional `?user_id=` filter on `/stats`.
- **Part 2:** complete. All four endpoints, list/detail split with precomputed counts, validation, duplicate-SKU 409, seed script.
- **What I deliberately did not do:** automated `*_test.go` files (the brief said optional and time was the constraint); pluggable storage interface (overkill for this scope, would be wrong now and right at the point of moving to Postgres); Dockerfile.

---

## AI tool disclosure

I used Anthropic's Claude as a pair-programming assistant: it scaffolded the package layout from the brief, drafted the rate-limiter algorithm and the list/detail data model, wrote the bulk of the README, and helped me reason about the two-level locking strategy. All code was reviewed line-by-line before submission; any bugs are mine.
