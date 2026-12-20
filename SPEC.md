# Tailread — Technical Spec (v1)

## Scope (Keep It Ultra-Lean)
1. Accept incoming **URLs, Markdown/text articles, or PDFs** pushed by an AI agent over Tailscale.
2. Sync to a **local offline reading list** on each client device. No offline client is included in this repository.
3. Clean article reader + native PDF viewing.
4. **Archive or remove** after reading, with offline-queued writes that converge cleanly.

## Frozen Data Schema (Hub SQLite)
- `id` (immutable ULID/UUID)
- `kind` (`article` | `pdf` | `link`)
- `title` (string)
- `source_url` (nullable string)
- `source_agent` (nullable string, e.g. `codex`, `claude`)
- `note` (nullable short agent summary / why-this-matters)
- `status` (`inbox` | `archived` | `deleted`)
- `body_sha256` (nullable hex SHA-256 of extracted Markdown/text or immutable PDF bytes)
- `body_bytes` (integer)
- `request_id` (unique nullable idempotency key for safe retries)
- `created_at`, `updated_at` (RFC 3339 UTC)

## HTTP API (Bound to `127.0.0.1`, Proxied via `tailscale serve --bg`)
- `POST /v1/items` — Ingest URL (server fetches with SSRF guard + size/time cap, extracts with `go-readability`, detects PDF responses, falls back to `link` if paywalled/blocked), raw Markdown/text, or multipart PDF upload. Supports `Idempotency-Key` / `request_id`.
- `GET /v1/items` — Complete metadata manifest with `ETag` (inbox + archived + deleted tombstones so clients converge without clock sync).
- `GET /v1/items/{id}/body` — Stream immutable Markdown/text or PDF bytes (`ETag` = `body_sha256`).
- `POST /v1/items/{id}/archive` — Idempotent archive (also supports unarchive).
- `DELETE /v1/items/{id}` — Final deletion (deletion wins over late offline archive).
- `GET /v1/hub` — Returns `{"service":"tailread"}` so `tailread setup` can recognize a hub. Requires the owner identity like every other route.

### Wire format

- Send JSON with exactly one of `url` or `text` (including Markdown), or send a multipart PDF in `file`. JSON with `url` may also carry `html`, the page as the client already loaded it. Optional fields are `title`, `source_agent`, `note`, and `request_id`. Each metadata field accepts up to 8192 bytes. The body limit is 32 MiB and the encoded request limit is 33 MiB.
- The first successful save for a key wins. If both key forms appear, they must match. Replays return the current item, including a deletion tombstone.
- The hub fetches public HTTP and HTTPS URLs with a 15-second timeout and up to five redirects. HTML over 4 MiB, failed requests, and suspected paywalls can produce a link. Paywall detection is heuristic. Private destinations and oversized responses return 422.
- With `html`, the hub extracts the article from the submitted markup and never requests `url`. It treats the markup as untrusted and applies the same cleanup, paywall heuristic, figure limits, and public-address checks as a fetched page. `html` over 4 MiB returns 413. `html` without `url`, or with `text`, returns 400. A page without a readable article becomes a link.
- Successful writes return an item with HTTP 200. Missing optional fields are omitted. The manifest is a JSON array in reverse insertion order. Send its quoted ETag in `If-None-Match` for a 304 when unchanged.
- Bodies use `text/plain; charset=utf-8` or `application/pdf`. A deleted or link-only body returns 404.
- Archive accepts an empty POST or `{"archived":true}`. Send `{"archived":false}` to restore the inbox status. A late archive or restore returns the deleted item unchanged.

## Offline Sync Contract (All Clients)
1. Sync manifest on launch, foreground, and pull-to-refresh.
2. Distinguish **"Offline (local library available)"** from **"Tailscale disconnected / hub unreachable"**—never show an empty list on network failure.
3. Prefetch unread bodies into app-owned temp files, verify `body_bytes` + `body_sha256`, and atomically rename into durable app storage before marking "Available offline".
4. Store archive/delete mutations in a persistent local outbox; replay idempotently on reconnect, then reconcile against the full manifest.
