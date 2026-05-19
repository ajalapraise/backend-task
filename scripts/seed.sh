#!/usr/bin/env bash
# Seed the running server with N products, each with 10 image URLs and 1 video URL.
# Usage:
#   ./scripts/seed.sh            # defaults: N=1000, BASE=http://localhost:8080
#   N=200 ./scripts/seed.sh
#   BASE=http://localhost:9000 ./scripts/seed.sh
#
# After seeding, prove the list endpoint stays fast:
#   curl -sS "$BASE/products?limit=20" | jq '.items | length, .total'
#   time curl -sS "$BASE/products?limit=20" > /dev/null
set -euo pipefail

N="${N:-1000}"
BASE="${BASE:-http://localhost:8080}"

# Sanity check: server reachable?
if ! curl -fsS "$BASE/healthz" >/dev/null; then
  echo "ERROR: server not reachable at $BASE — start it with 'go run .' first" >&2
  exit 1
fi

echo "Seeding $N products to $BASE ..."
start_ts=$(date +%s)

for i in $(seq 1 "$N"); do
  # Pad SKU so duplicates are impossible across runs (combine with PID).
  sku=$(printf "SKU-%05d-%d" "$i" "$$")
  curl -fsS -X POST "$BASE/products" \
    -H 'Content-Type: application/json' \
    -d "$(cat <<JSON
{
  "name": "Product $i",
  "sku": "$sku",
  "image_urls": [
    "https://cdn.example.com/products/$sku/img-1.jpg",
    "https://cdn.example.com/products/$sku/img-2.jpg",
    "https://cdn.example.com/products/$sku/img-3.jpg",
    "https://cdn.example.com/products/$sku/img-4.jpg",
    "https://cdn.example.com/products/$sku/img-5.jpg",
    "https://cdn.example.com/products/$sku/img-6.jpg",
    "https://cdn.example.com/products/$sku/img-7.jpg",
    "https://cdn.example.com/products/$sku/img-8.jpg",
    "https://cdn.example.com/products/$sku/img-9.jpg",
    "https://cdn.example.com/products/$sku/img-10.jpg"
  ],
  "video_urls": [
    "https://cdn.example.com/products/$sku/demo.mp4"
  ]
}
JSON
)" > /dev/null

  if (( i % 100 == 0 )); then
    echo "  ... created $i / $N"
  fi
done

elapsed=$(( $(date +%s) - start_ts ))
echo "Done. Created $N products in ${elapsed}s."
echo
echo "Try the list endpoint:"
echo "  curl -sS '$BASE/products?limit=20' | head -c 400"
