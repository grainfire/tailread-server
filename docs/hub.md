# Run Tailread

## Try the hub locally

Use the Go version in `go.mod`. From the repository root, run these commands.

```sh
go build -o build/tailread .
build/tailread serve -data ./data
```

In a second terminal, point the CLI at the local hub.

```sh
export TAILREAD_URL=http://127.0.0.1:8787
build/tailread status
build/tailread add -agent codex -key "$(uuidgen)" https://go.dev/doc/effective_go
printf '# Notes\nRead on the train.\n' | build/tailread add -title Notes -
open "$TAILREAD_URL/library"
```

Select a title to read its saved text or PDF. A **Link only** title opens the original site. Use **Archive** in the list or reader to move an item out of the inbox. Select **Restore** in the archive to return it. Search starts in Inbox. Switch to Archive to search archived items with the same query. SQLite FTS5 matches word prefixes in article text, metadata, and extracted PDF text. It indexes saved content once on upgrade and new content at ingest. PDF indexing needs Poppler’s `pdftotext` in PATH or under `/opt/homebrew/bin`. It uses up to 4 MiB of extracted text and skips extraction after eight seconds. Scans without a text layer and failed extractions remain searchable by metadata.

Select **Add note** under an item, or at the top of the reader, to write a short note about it. Select **Edit note** to change it or **Remove note** to clear it. Notes are plain text up to 2000 characters and are included in search.

In an article, select text to highlight it or add a note to the passage. The buttons appear beside the selection, or at the bottom of a touch screen. A passage can cross paragraphs, lists, tables, and code, up to 10,000 characters. Highlights may overlap, and selecting a shared part opens the shorter one. **Cancel** on a new note saves nothing. If the hub cannot be reached, the note stays in the editor and in that browser until it is saved or cancelled. Highlights are stored on the hub and appear on all your devices. They stay on the **Highlights** page after you archive or delete the article, until you delete them there. If a passage can no longer be found in the article, its highlight stays on that page and says so.

Select the star on an item to mark it as a favorite. Select **Favorites** or a tag under the tabs to filter the list, and select it again to remove the filter. Selecting several tags shows items that have all of them. Check the boxes beside items to show a bar for tagging, favoriting, or archiving them together. Separate several tags with commas. Deleting is only available from the CLI and the API.

While searching, the banner gives way to the match count for the active tab. Highlighted excerpts focus on the matching passage.

The moon button switches between light and dark. The initial theme follows your system. Article reading position syncs as a percentage after a pause or on leaving the page. The last update received by the hub wins. If a save has not reached the hub, reopening the article on the same device still shows its place there, unless another device has saved since. PDFs open in the device viewer.

Select **Enlarge** on a saved figure, then **Zoom in** to inspect details. Scroll to pan. Use **Fit to screen**, **Close**, or Escape to return. Dark mode changes the background behind transparent images without recoloring the chart.

New HTML captures retain heading levels, inline code, emphasis, superscripts, subscripts, and public web links that survive article extraction. Citation links open the original source. Tailread converts basic tables to Markdown and saves static PNG, JPEG, GIF, and WebP figures found by Readability. It attempts up to 12 images with a combined 12-second timeout, 4 MiB per image, and 12 MiB of saved images per article. Interactive charts and complex table layouts may require the original page. Existing articles keep their original bodies.

In the reader, select **Aa** to change the size, font, and color of the text. **Reset** restores the defaults. The browser remembers your choices. Stop the server with Ctrl+C. Run `unset TAILREAD_URL` to return to your saved hub.

## Install a hub on a Mac

Use a personal Tailscale account on an untagged Mac that stays on. Connect to Tailscale, then enable MagicDNS and HTTPS certificates on the [DNS page](https://login.tailscale.com/admin/dns) of the admin console. The installer needs Python 3.9 or newer, the Tailscale CLI, and a logged-in macOS desktop session. Building from source also needs Go.

In an extracted server archive the installer is `tailread-server/install-hub.py`. In the repository it is `scripts/install-hub.py`.

1. Run `python3 scripts/install-hub.py` to check the node, account, HTTPS domain, Serve configuration, and launch agent file.
2. Run `python3 scripts/install-hub.py --install` to install or update the service. This replaces the Tailread executable and restarts the user agent. It leaves the library in place. The installer reads the Mac's address from Tailscale, saves it for the local CLI, and prints the setup command for your other devices.
3. On a device signed into the same Tailscale account, open the library URL printed by the installer. If the Mac's Tailscale name changes, run the installer again here and `tailread setup` on each client.
4. Run `tailread status` from a shell with `~/.local/bin` on its path. The command checks the manifest and reports the local Tailscale state on connection failure when the CLI is available.

The installer configures [Tailscale Serve](https://tailscale.com/docs/features/tailscale-serve) on the node's tailnet HTTPS port 443. It refuses an existing conflicting route or active Funnel. The Go process binds only to `127.0.0.1:8787`. No router configuration is needed. The installer leaves other Serve ports alone.

Serve supplies the authenticated user's login and strips client-supplied identity headers. The installed hub rejects requests with a missing or different login. Tagged devices lack a user identity. Local processes on the Mac can supply the header directly, so the Mac and its users must be trusted. Never forward another proxy or public listener to this port. The standalone development command accepts local hosts without a login.

The LaunchAgent runs after macOS login. Check `launchctl print gui/$(id -u)/net.tailread.hub` and `tailscale serve status` to diagnose startup. The database, blobs, and hub log live under `~/Library/Application Support/Tailread/`. Back up the whole directory while the hub is stopped. Deletion hides the body and retains a tombstone. It does not erase stored bytes.

If port 8787 or HTTPS port 443 is already in use, choose others with `--port` and `--https-port`, as described [below](#choose-ports).

## Install a hub on Linux

Use a personal Tailscale account on an untagged computer that stays on, with MagicDNS and HTTPS certificates enabled as for a Mac. The installer needs Python 3.9 or newer, `curl`, the Tailscale CLI, and a distribution that uses systemd. It supports x86-64 and ARM64. Run it as your own user, without `sudo`.

1. Run `python3 install-hub.py` to check the computer. It changes no services or Tailscale settings.
2. Run `python3 install-hub.py --install` to install or update the hub.
3. Follow any steps it prints, then open the library URL on another device.

| What | Where |
| --- | --- |
| Program, also the command-line client | `~/.local/bin/tailread` |
| Library | `${XDG_DATA_HOME:-~/.local/share}/tailread` |
| Service | `~/.config/systemd/user/tailread-hub.service` |
| Client settings | `~/.config/tailread/client.json` |

The installer replaces an existing Tailread client with the matching server program, which includes the same commands. If this computer's client already uses another hub, that setting stays.

**Keep it running.** A systemd user service stops when you log out. To start the hub with the computer and keep it running, allow lingering once. The installer prints this command if you need it.

```sh
sudo loginctl enable-linger "$USER"
```

**Allow Serve.** Tailscale on Linux lets only root change Serve until you name an operator. The installer stops before changing anything and prints this command if you need it. Run it once, then run the installer again.

```sh
sudo tailscale set --operator="$USER"
```

**Search inside PDFs.** Install `pdftotext`. The package is `poppler` on Arch, `poppler-tools` on openSUSE, and `poppler-utils` on Debian, Ubuntu, Fedora, and Alpine.

Tailscale Serve and the identity checks work as described for a Mac, so the same rule applies: the computer and its users must be trusted. Diagnose startup with these commands.

```sh
systemctl --user status tailread-hub
journalctl --user -u tailread-hub
tailscale serve status
```

**Without systemd.** Start the hub yourself with the program for your processor. Always include `-tailscale-login` when using Serve, and do not use Tailscale Funnel or another proxy.

```sh
bin/linux-amd64 serve -data ./data -tailscale-login you@example.com
tailscale serve --bg --https=443 http://127.0.0.1:8787
```

## Choose ports

The hub uses port 8787 on its own computer and HTTPS port 443 on the tailnet. On a first install, if another program uses 8787, the installer picks the next free port and says so. It never replaces another Serve route.

```sh
python3 install-hub.py --install --port 9000 --https-port 8443
```

The installer saves the ports in `install.json` in the library folder. Later updates reuse them, so you can leave the options out. To change a port, run the installer again with the new value. It moves the Serve route too.

`tailread setup` only looks for hubs on HTTPS port 443. With another port, connect each device with the full address that the installer prints, such as `tailread setup https://your-hub.your-tailnet.ts.net:8443`.

## Remove a hub

```sh
python3 install-hub.py --uninstall
```

This stops and removes the service and turns off its Serve route on macOS and Linux. It leaves other Serve routes alone, and keeps the library and the `tailread` command. Run `--install` to bring the hub back with the same library and ports.

## Connect a client

Install the client, then run `tailread setup`. It reads `tailscale status --json`, asks your own online devices over HTTPS whether they run Tailread, and saves the hub you confirm. It skips tagged devices and devices owned by other people. A hub only answers its owner.

| Command | Effect |
| --- | --- |
| `tailread setup` | Find the hub and ask before saving |
| `tailread setup -yes` | Save the hub without asking if there is exactly one |
| `tailread setup https://your-hub.your-tailnet.ts.net` | Check and save this hub |
| `tailread setup -show` | Print the current hub and where it is set |

You can also select **Connect a device** at the bottom of the web library and copy the command shown there.

The setting is saved in `~/.config/tailread/client.json` on Linux and `~/Library/Application Support/tailread/client.json` on macOS. On the hub Mac that is the same folder as the library. `TAILREAD_URL` overrides the saved hub.

## Upgrade

Early clients had a built-in hub address. Current clients need `TAILREAD_URL` or a saved hub.

1. Upgrade the hub first with `install-hub.py --install`. Setup cannot recognize a hub that predates `tailread setup`. On its first start, a hub with tags and favorites upgrades the library in place in one transaction. Existing items keep all their data. An older hub can still open the upgraded library, but it ignores tags and favorites. The first start of a hub with highlights upgrades the library in the same way. Version 0.6.5 can still open it, and leaves the highlights alone. Notes need no upgrade, but `tailread note` and editing notes in the library need a hub that supports `PATCH /v1/items/{id}`. The `search`, `list`, `read`, `tags`, `tag`, `favorite`, `archive`, and `delete` commands need the upgraded hub.
2. On each client, move the old files aside, because the installer does not overwrite files that differ.

   ```sh
   mv ~/.local/bin/tailread ~/.local/bin/tailread.old
   for dir in ~/.agents ~/.claude; do
     file="$dir/skills/tailread/SKILL.md"
     if [ -e "$file" ]; then mv "$file" "$file.old"; fi
   done
   ```

3. Install the new client, then run `tailread setup` and `tailread status`.

A client with `TAILREAD_URL` set keeps working without setup. To move it to the saved setting, run `tailread setup`, then remove `TAILREAD_URL` from your shell profile or agent settings.

## Check a build

```sh
go test -race ./...
go vet ./...
python3 scripts/smoke.py
python3 scripts/test_install_hub.py
```

The smoke test uses temporary storage, temporary settings, and a random loopback port. Add `--online` to fetch a public article from go.dev and a test PDF from W3C. The test simulates Serve identity headers locally. Only a live tailnet check verifies the proxy. The installer test uses fake system commands and changes nothing on your computer.
