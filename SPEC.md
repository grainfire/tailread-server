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
- `note` (nullable plain text, at most 2000 characters: the owner's reminder or context for the item)
- `status` (`inbox` | `archived` | `deleted`)
- `body_sha256` (nullable hex SHA-256 of extracted Markdown/text or immutable PDF bytes)
- `body_bytes` (integer)
- `request_id` (unique nullable idempotency key for safe retries)
- `created_at`, `updated_at` (RFC 3339 UTC)
- `favorite` (boolean, default `false`)
- `tags` (sorted list of unique tags, default `[]`)

`favorite` and `tags` arrived in library version 3 (SQLite `user_version` 3). The hub adds them on startup in one transaction: an `items.favorite` column and an `item_tags(id, tag)` table. Existing items keep every field and start with no tags. If the upgrade fails, the library stays at version 2. Changing tags or the favorite flag updates `updated_at`. Deleting an item clears both.

## HTTP API (Bound to `127.0.0.1`, Proxied via `tailscale serve --bg`)
- `POST /v1/items` — Ingest URL (server fetches with SSRF guard + size/time cap, extracts with `go-readability`, detects PDF responses, falls back to `link` if paywalled/blocked), raw Markdown/text, or multipart PDF upload. Supports `Idempotency-Key` / `request_id`.
- `GET /v1/items` — Complete metadata manifest with `ETag` (inbox + archived + deleted tombstones so clients converge without clock sync).
- `GET /v1/items/{id}/body` — Stream immutable Markdown/text or PDF bytes (`ETag` = `body_sha256`).
- `POST /v1/items/{id}/archive` — Idempotent archive (also supports unarchive).
- `DELETE /v1/items/{id}` — Final deletion (deletion wins over late offline archive).
- `GET /v1/items/{id}` — One item's metadata, including a deletion tombstone.
- `PATCH /v1/items/{id}` — Set, replace or clear the item's note.
- `GET /v1/items/{id}/text` — Readable text for agents: an article's Markdown or a PDF's extracted text layer (empty when the PDF has none).
- `GET /v1/search` — Search or list inbox and archived items, newest first. There is no relevance ranking.
- `GET /v1/tags` — Tags on inbox and archived items with counts.
- `POST /v1/items/{id}/tags` — Add, remove or replace tags.
- `POST /v1/items/{id}/favorite` — Idempotent favorite (also supports unfavorite).
- `POST /v1/bulk` — One action over up to 500 items in a single transaction.
- `GET /v1/hub` — Returns `{"service":"tailread"}` so `tailread setup` can recognize a hub. Requires the owner identity like every other route.

### Wire format

- Send JSON with exactly one of `url` or `text` (including Markdown), or send a multipart PDF in `file`. JSON with `url` may also carry `html`, the page as the client already loaded it. Optional fields are `title`, `source_agent`, `note`, and `request_id`. Each metadata field accepts up to 8192 bytes. The body limit is 32 MiB and the encoded request limit is 33 MiB.
- The first successful save for a key wins. If both key forms appear, they must match. Replays return the current item, including a deletion tombstone.
- The hub fetches public HTTP and HTTPS URLs with a 15-second timeout and up to five redirects. HTML over 4 MiB, failed requests, and suspected paywalls can produce a link. Paywall detection is heuristic. Private destinations and oversized responses return 422.
- With `html`, the hub extracts the article from the submitted markup and never requests `url`. It treats the markup as untrusted and applies the same cleanup, paywall heuristic, figure limits, and public-address checks as a fetched page. `html` over 4 MiB returns 413. `html` without `url`, or with `text`, returns 400. A page without a readable article becomes a link.
- Successful writes return an item with HTTP 200. Missing optional fields are omitted. The manifest is a JSON array in reverse insertion order. Send its quoted ETag in `If-None-Match` for a 304 when unchanged.
- Bodies use `text/plain; charset=utf-8` or `application/pdf`. A deleted or link-only body returns 404.
- Archive accepts an empty POST or `{"archived":true}`. Send `{"archived":false}` to restore the inbox status. A late archive or restore returns the deleted item unchanged.

### Tags, favorites and bulk actions

- A tag is lowercased, and runs of spaces become one `-`. A leading `#` is dropped. Tags may contain letters, digits, marks and `- _ . / +`, up to 64 bytes each. An item has at most 32 tags. Invalid tags return 400.
- `POST /v1/items` accepts `tags`: a JSON array, or repeated `tags` fields in a multipart upload. Replays keep the tags of the first save.
- `POST /v1/items/{id}/tags` takes `{"tags":[...]}` to replace all tags, or `{"add":[...],"remove":[...]}`. It returns the item.
- `POST /v1/items/{id}/favorite` accepts an empty POST or `{"favorite":true}`. Send `{"favorite":false}` to unmark it. It returns the item.
- `POST /v1/bulk` takes `{"ids":[...],"action":"...","tags":[...]}`. Actions are `tag`, `untag`, `set` (replace tags), `favorite`, `unfavorite`, `archive`, `restore` and `delete`. Only the tag actions take `tags`. It returns `{"items":[...],"missing":[...]}` with the current state of each item found, once per ID, and the IDs it did not find. Deleted items are returned unchanged. Items that already match keep their `updated_at`.
- Tags are part of each item's searchable metadata, so a search for a tag also finds the items that carry it.

### Notes

- A note is plain text the owner attaches to an item, such as why it was saved. Send it as `note` on any `POST /v1/items` (JSON for URLs, page HTML and text, or a multipart field beside a PDF).
- The hub turns CRLF, CR and Unicode line or paragraph separators into `\n`, drops other control characters and trims surrounding space. A blank note is no note. After that, a note may have at most 2000 characters (Unicode code points). A longer note returns 400.
- `PATCH /v1/items/{id}` takes exactly `{"note":"..."}`. `{"note":""}` or `{"note":null}` clears it. It returns the item. Changing the note updates `updated_at`. The same note again leaves the item unchanged. A deleted item is returned unchanged.
- Notes are part of each item's searchable metadata. Editing a note updates the search index in the same transaction.
- Clients must treat notes as untrusted text. The web library escapes them and never renders them as HTML or Markdown.
- Notes use the `note` column every library version has, so they need no schema upgrade. Older notes longer than 2000 characters are kept until edited.

### Highlights

- Library version 4 (SQLite `user_version` 4) adds a `highlights` table and its search index in one transaction. Version 3 programs open the library and ignore them. Highlights change neither the item nor the manifest.
- A highlight has `id` (UUID), `item_id`, `text` (1 to 10,000 characters), `prefix` and `suffix` (up to 256 characters around it), `position`, an optional `note` (the same rules as an item's note), `created_at` and `updated_at`. Only articles can have highlights.
- `position` counts the UTF-16 units before the passage in the article's rendered text, without whitespace and control characters. It is a hint. The hub finds the passage by `text`, takes the place whose surroundings match best, and returns it as `start`, counted the same way. Most of the surroundings must match, and equally good places are told apart only by the exact `position`. Otherwise `start` is missing, and clients must not mark any passage.
- `GET /v1/items/{id}/highlights` returns `{"highlights":[...]}`, oldest first.
- `POST /v1/items/{id}/highlights` takes `id`, `text`, `prefix`, `suffix`, `position` and `note`, and returns the highlight. Only `text` is required. Send the same `id` on every retry: the first save wins and is returned. An `id` that was deleted or belongs to other text returns 409. A deleted article returns 404.
- `PATCH /v1/highlights/{id}` takes exactly `{"note":"..."}`, where an empty note or `null` clears it. `DELETE /v1/highlights/{id}` can be repeated. `POST /v1/highlights/{id}/restore` undoes it.
- `GET /v1/highlights` takes `q`, `notes=true`, `item`, `limit` (1 to 200, default 50) and `after`. It returns `{"highlights":[...],"total":n,"next":"..."}`, grouped by article, with the newest first. Each has the article's `title`, `source_url` and `item_deleted`. Send `next` as `after` for the following page.
- Deleting an article keeps its highlights. Deleting a highlight hides it and does not erase the stored text, as for articles.

### Search and reading for agents

- `GET /v1/search` takes `q` (optional full-text query with the library's prefix matching), `status` (`inbox`, `archived` or `all`, the default), `tag` (repeat or separate with commas; items must have every tag), `favorite=true`, `since` and `until` (`YYYY-MM-DD` in UTC or RFC 3339; `until` includes that day) and `limit` (1 to 100, default 20). It returns `{"items":[...],"total":n}`. Each item has the usual fields, `progress` (reading position, 0 to 10000) and, for body matches, a plain-text `excerpt`. `total` counts every match before `limit`.
- Order differs by client. `/v1/search` and the CLI always list the newest item first. The web library lists items whose title has every search word first, then the rest, each part newest first.
- `GET /v1/items/{id}/text` returns `text/plain; charset=utf-8`. Link-only and deleted items return 404.
- These routes only read. Like every route, they require the owner identity. Writes go through `CrossOriginProtection`.

### Web library

- `/library` and `/read/{id}` are pages for people, not an API. When a request there fails and its `Accept` header includes `text/html`, the hub answers with a page and a way back, using the same status code as the JSON error. `/v1` routes always answer with JSON errors, except that opening a missing PDF as a browser document shows the page. The identity check always answers with JSON.
- The reader lists the sections of an article that has at least 3 headings and 3,000 bytes of text (about 500 English words). It leaves out a first heading that repeats the title, headings without words, and headings inside quotes, tables or code. Heading IDs are `section-1`, `section-2` and so on, in article order, and never contain article text.
- `back` in a form or a reader address is accepted only for `/library`, `/highlights` and `/read/{id}`, and is rebuilt from its parts.
- `notice` in an address is a random key for a confirmation kept in memory. Undo reverses only the items that action changed, and works once.

## Offline Sync Contract (All Clients)
1. Sync manifest on launch, foreground, and pull-to-refresh.
2. Distinguish **"Offline (local library available)"** from **"Tailscale disconnected / hub unreachable"**—never show an empty list on network failure.
3. Prefetch unread bodies into app-owned temp files, verify `body_bytes` + `body_sha256`, and atomically rename into durable app storage before marking "Available offline".
4. Store archive/delete mutations in a persistent local outbox; replay idempotently on reconnect, then reconcile against the full manifest.
