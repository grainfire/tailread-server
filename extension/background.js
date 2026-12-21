import { capturePage } from "./capture.js";
import { HubError, saveItem, savedHub } from "./hub.js";

// Saving lives here so that closing the popup does not cancel it.
async function save({ tabId, note, key }) {
  const hub = await savedHub();
  if (!hub) throw new HubError("Add your hub address in Settings first.", true);
  let page;
  try {
    [{ result: page }] = await chrome.scripting.executeScript({ target: { tabId }, func: capturePage });
  } catch {
    throw new HubError("Chrome does not let extensions read this page.");
  }
  if (!page) throw new HubError("Tailread could not read this page. Reload it and try again.");
  if (page.unsupported) throw new HubError("Only web pages can be saved. PDFs and other files are not supported yet.");
  const item = await saveItem(hub, { ...page, note, source_agent: "chrome-extension", request_id: key });
  const id = encodeURIComponent(item.id);
  return { item, link: item.kind === "article" ? `${hub}/read/${id}` : `${hub}/library#item-${id}` };
}

// The badge reports the result if the popup is already closed. Chrome clears it when the tab navigates.
async function badge(tabId, text, color, title) {
  try {
    await chrome.action.setBadgeBackgroundColor({ tabId, color });
    await chrome.action.setBadgeText({ tabId, text });
    await chrome.action.setTitle({ tabId, title });
  } catch {
    // The tab was closed.
  }
}

async function handle(message) {
  const { tabId } = message;
  await badge(tabId, "…", "#56667b", "Saving to Tailread…");
  try {
    const result = await save(message);
    const full = result.item.kind === "article";
    await badge(tabId, full ? "✓" : "~", full ? "#1c7a45" : "#8a5a00", full ? "Saved to Tailread" : "Only the link was saved to Tailread");
    return { ok: true, ...result };
  } catch (error) {
    const known = error instanceof HubError;
    if (!known) console.error(error);
    const text = known ? error.message : "Something went wrong. Try again.";
    await badge(tabId, "!", "#b3261e", `Not saved: ${text}`);
    return { ok: false, error: text, settings: known && error.settings };
  }
}

chrome.runtime.onMessage.addListener((message, sender, respond) => {
  if (message.type !== "save") return;
  handle(message).then(respond);
  return true;
});
