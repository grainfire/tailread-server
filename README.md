<h1 align="center">Tailread</h1>

<p align="center">A private read-later library for you and your AI agents, served only on your Tailscale network.</p>

<p align="center">
  <a href="https://github.com/grainfire/tailread-server/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/grainfire/tailread-server"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/grainfire/tailread-server"></a>
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> ·
  <a href="#usage">Usage</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="docs/hub.md">Hub guide</a> ·
  <a href="SPEC.md">API</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/library-dark.png">
  <img alt="The Tailread library, showing an inbox with sample articles, notes and a PDF" src="docs/images/library-light.png">
</picture>

Tailread runs on a computer you own. Agents and scripts save links, notes, and PDFs with one command, and you read them in a browser on any of your devices.

## Small by design

Tailread is one small Go program that builds on the Tailscale network you already have.

- **Light enough to forget.** The hub is a single 16 MB program. Idle on an Apple silicon Mac mini with a small library, it used about 15 MB of memory and almost no processor time.
- **Nothing extra to run.** Articles, search, and the web reader are all in that one program. There is no Docker, separate database server, or cloud account to manage.
- **Tailscale does the networking.** It already provides secure access, HTTPS, and your identity, so Tailread adds no passwords, public ports, or second login.

## Features

- **Save from anywhere.** Send a URL, Markdown, plain text, or a PDF from the command line.
- **Made for agents.** The included [skill](skill/SKILL.md) teaches coding agents to save things for you, tag them, and answer questions from what you saved. Retries do not create duplicates.
- **Clean articles.** Tailread extracts the text of a web page and keeps links, tables, code, and figures where it can.
- **Full-text search.** Search your inbox or archive, including text inside PDFs. The web library shows title matches first.
- **Notes.** Attach a short note when you save, such as why it matters. Notes show on each card and at the top of the reader, you can edit them in the library, and search finds them.
- **Highlights.** Select text in an article to highlight it, with a note if you like. The Highlights page collects them all, with its own search, and keeps them even when you delete the article.
- **Tags and favorites.** Tag and star items, filter by them, and select several items to tag, favorite, or archive at once.
- **Comfortable reading.** Use dark mode, adjustable text, and zoomable figures. Your place in an article syncs between devices.
- **Contents for long articles.** Point at the marks beside the text, or use the contents button on a phone, to jump to a section.
- **Private by default.** The hub listens only on its own computer. Tailscale Serve makes it available to your tailnet, and the hub accepts only your Tailscale login.

## Quick start

You need [Tailscale](https://tailscale.com/download) on each device, signed in to the same personal account. [MagicDNS and HTTPS certificates](https://login.tailscale.com/admin/dns) must be on for your tailnet. Release downloads include macOS and Linux builds for ARM64 and x86-64.

### 1. Set up the hub

Choose a Mac or a Linux computer that stays on. It needs Python 3.9 or newer and the `tailscale` command on its PATH. Linux also needs systemd. In a new folder, run:

```sh
curl -fsSLO https://github.com/grainfire/tailread-server/releases/latest/download/tailread-server.tar.gz
curl -fsSLO https://github.com/grainfire/tailread-server/releases/latest/download/SHA256SUMS
grep ' tailread-server.tar.gz$' SHA256SUMS | shasum -a 256 -c -
tar -xzf tailread-server.tar.gz
python3 tailread-server/install-hub.py
```

On Linux without `shasum`, use `sha256sum -c -`. Stop if the checksum does not match. The last command only checks your setup. If it passes, install the hub:

```sh
python3 tailread-server/install-hub.py --install
```

The installer finds the computer's Tailscale address, starts the hub as a background service, and prints the command for connecting your other devices. The server includes the command-line client, so skip step 2 on this computer.

On Linux, the hub runs as a systemd user service. The installer prints any remaining step, such as the command that keeps the hub running while you are logged out. If HTTPS port 443 on your tailnet address is already in use, add `--https-port 8443`. See the hub guide for [Linux details](docs/hub.md#install-a-hub-on-linux) and [removal](docs/hub.md#remove-a-hub).

For PDF text search, install [Poppler](https://poppler.freedesktop.org/) on the hub, for example with `brew install poppler` on a Mac or `sudo apt install poppler-utils` on Debian and Ubuntu.

### 2. Connect your other devices

On each Mac or Linux computer that will save items, use a new folder and run:

```sh
curl -fsSLO https://github.com/grainfire/tailread-server/releases/latest/download/tailread-client.tar.gz
curl -fsSLO https://github.com/grainfire/tailread-server/releases/latest/download/SHA256SUMS
grep ' tailread-client.tar.gz$' SHA256SUMS | shasum -a 256 -c -
tar -xzf tailread-client.tar.gz
sh tailread-client/install.sh
```

The installer adds `tailread` to `~/.local/bin`, installs the agent skill for Codex, Gemini, and Claude, and starts `tailread setup`. Setup looks for a hub on your own online devices and asks before saving it:

```text
Looking for a Tailread hub on your online devices in your-tailnet.ts.net (3 to check)
Use https://your-hub.your-tailnet.ts.net? [Y/n]
```

Make sure `~/.local/bin` is on your PATH. Phones and tablets need no client for reading: open the library address in a browser.

On Linux without `shasum`, use `sha256sum -c -`. To install the skill for one agent only, add `codex`, `gemini`, or `claude` after `install.sh`. The installer does not overwrite files that differ, so see [how to upgrade](docs/hub.md#upgrade) if you have an older version.

## Usage

```sh
tailread add https://go.dev/doc/effective_go
tailread add -note "Read before Friday" -tag go -tag style ./report.pdf
tailread add -m "For the deal memo" https://example.org/article
echo "# Meeting notes" | tailread add -title "Meeting notes" -
tailread status
```

Or ask an agent with the skill installed: "Save this to my reading list. It is for the deal memo." The agent saves your reason as the item's note.

A note is plain text up to 2000 characters. `-m` is short for `-note`.

### Search, read, and organize

| Command | What it does |
| --- | --- |
| `tailread search [flags] QUERY` | Full-text search of the inbox and archive, newest first |
| `tailread list [flags]` | Recent items |
| `tailread read [-max-chars N] [-offset N] [-outline] ID` | An item's text as Markdown, in chunks |
| `tailread tags` | Tags in use, with counts |
| `tailread note ID TEXT` | Add or replace an item's note. Use `-` as TEXT to read it from standard input |
| `tailread note -clear ID` | Remove an item's note |
| `tailread tag [-remove\|-set] TAGS ID...` | Add, remove, or replace comma-separated tags |
| `tailread favorite [-remove] ID...` | Mark or unmark favorites |
| `tailread archive [-restore] ID...` | Archive items or return them to the inbox |
| `tailread delete ID...` | Delete items |

`search` and `list` accept `-tag` (repeat to require several), `-favorite`, `-status inbox|archived|all`, `-since` and `-until` (`YYYY-MM-DD`), and `-limit`. `read` prints up to 12,000 characters at a time and ends with the command for the next chunk. Every command accepts `-json` for scripts and agents. To act on many items, pass several IDs, or `-` to read IDs from standard input:

```sh
tailread search -json -tag copd deals | jq -r '.items[].id' | tailread tag deals-2026 -
```

Ask an agent: "What have I saved about COPD deals?" It searches your library, reads the best matches, and answers with links to them.

Notes appear in `list`, `search`, and `read` output, and in `-json` as `note`. Searching for words in a note finds the item.

In the web library, a note appears on its card and in full at the top of the reader. Select **Add note** or **Edit note** on a card or in the reader to change it. Select the star to mark a favorite, and select a tag or **Favorites** to filter. **All tags** lists every tag. Check the box beside several items to tag, favorite, or archive them together. Archiving and restoring show a message with **Undo**.

In an article, select text and choose **Highlight** or **Add note**. Select a highlight to read, edit, copy, or delete it. The **Highlights** tab lists them by article, newest first. Search it, show only highlights **With notes**, or select **Open in article** to go back to the passage. PDFs open in the browser's own viewer and cannot be highlighted.

Pages that block access or need a subscription may be saved as a link only. The [hub guide](docs/hub.md) lists size limits and other details.

### Chrome extension

Save the page you are reading, including articles you are signed in to. See [the extension guide](extension/README.md) to load it in Chrome and connect it to your hub.

## Configuration

`tailread setup` is the only step most people need.

| Command | What it does |
| --- | --- |
| `tailread setup` | Finds your hub and asks before saving it |
| `tailread setup -yes` | Saves the hub without asking if there is exactly one |
| `tailread setup https://your-hub.your-tailnet.ts.net` | Checks and saves a specific hub |
| `tailread setup -show` | Prints the current hub and where it is set |

If setup cannot find the hub, open the library, select **Connect a device**, and copy the command shown there.

Set `TAILREAD_URL` to override the saved hub, for example in a script or a container.

## How it works

```mermaid
flowchart LR
  agents["Agents and scripts<br/>tailread add"]
  browser["Browser<br/>on your devices"]
  subgraph hub["Your hub computer"]
    serve["Tailscale Serve<br/>HTTPS and identity"]
    app["Tailread<br/>127.0.0.1:8787"]
    data[("SQLite and files")]
    serve --> app --> data
  end
  agents -->|tailnet| serve
  browser -->|tailnet| serve
  app -->|fetches saved pages| web["Public web"]
```

The hub is one Go program. It stores the library on its own disk and never fetches addresses on your private network.

## Project status

Tailread is young and built for one person per hub. The hub, its macOS and Linux installer, the web reader, the command-line client, and the agent skill work today. Reading needs a connection to the hub. Native apps and offline reading are not included. The [spec](SPEC.md) describes how clients can sync for offline use.

## Development

Use the Go version in [go.mod](go.mod).

```sh
go build -o build/tailread .
go test -race ./...
go vet ./...
python3 scripts/smoke.py
python3 scripts/test_install_hub.py
node scripts/library_e2e.mjs
node scripts/position_e2e.mjs
node scripts/look_e2e.mjs
node scripts/highlights_e2e.mjs
node scripts/extension_e2e.mjs
scripts/package.sh
```

The five Node scripts need Node 22 or newer and Chrome. They use a throwaway Chrome profile and made-up pages. The last command builds the release archives and checksums in `dist/`.

- [Hub guide](docs/hub.md): local development, installation, upgrades, and removal
- [Spec](SPEC.md): HTTP API, data model, and sync rules

## License

Tailread is available under the [MIT License](LICENSE). Release archives include the licenses of third-party software in `THIRD_PARTY_NOTICES.txt`.
