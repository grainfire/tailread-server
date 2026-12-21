# Tailread for Chrome

Save the page you are reading to your Tailread hub as a clean article. The extension uses the page already loaded in Chrome, so an article you can read while signed in saves in full.

It does not get around paywalls. It never requests the article itself, and it leaves out text that the page hides or cuts off. If you only see a preview, expand the article or sign in first.

## Install

1. Update your hub to v0.4.0 or newer.
2. Open `chrome://extensions` and turn on **Developer mode**.
3. Download `tailread-chrome-extension.zip` from the [latest release](https://github.com/grainfire/tailread-server/releases/latest) and unzip it, or use the `extension` folder of a clone. Select **Load unpacked** and choose that folder. Keep the folder where it is. Chrome loads the extension from it.
4. Open the Tailread popup and select **Settings**. Enter the hub address that `tailread setup -show` prints, such as `https://your-hub.your-tailnet.ts.net`, and select **Save address**.
5. Allow access when Chrome asks. Wait for "Your hub is ready."

The computer must be signed in to Tailscale with the hub owner's account. For a local test hub, use `http://127.0.0.1:8787`.

## Use

Select the Tailread button or press Alt+Shift+R (Option+Shift+R on a Mac, Alt+Shift+S on Linux). Add a note if you like, such as why you are saving the page. It appears with the item in the library and reader, and you can edit it there later. Then press Enter or select **Save page**. Shift+Enter starts a new line in the note. You can close the popup while it saves. The popup then links to the article, or to the library if only the link was saved. The button shows ✓ for a saved article, ~ if only the link was saved, or ! if the save failed. Change the shortcut at `chrome://extensions/shortcuts`.

## Access

- `activeTab` and `scripting` read the current page only after you open Tailread on it.
- `storage` keeps the hub address on this computer.
- Access to your hub is requested when you save its address. Changing the address drops access to the old one.

## Limits

- PDFs, files, and Chrome's own pages cannot be saved.
- The hub downloads figures itself without your sign-in. Figures that need a login are skipped.
- Text inside embedded frames and web components is not saved.
- The hub accepts up to 4 MiB of page HTML. The extension removes scripts, styles, and form values first.

## Test

From the repository root, run `node scripts/extension_e2e.mjs`. It needs Go, Node 22 or newer, and Chrome. It uses a throwaway Chrome profile, a temporary library, and made-up pages.
