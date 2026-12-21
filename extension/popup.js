import { savedHub } from "./hub.js";

const $ = (id) => document.getElementById(id);
const key = crypto.randomUUID(); // a retry from this popup cannot save the page twice

function show(kind, text) {
  $("status").className = kind;
  $("status").textContent = text;
  $("status").hidden = false;
}

$("settings").addEventListener("click", () => chrome.runtime.openOptionsPage());

const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
$("page").textContent = tab?.title ?? "";
$("note").addEventListener("keydown", (event) => {
  // Enter that confirms a word in an input method is not a save.
  if (event.key !== "Enter" || event.shiftKey || event.isComposing) return;
  event.preventDefault();
  $("form").requestSubmit($("save"));
});
$("form").addEventListener("submit", async (event) => {
  event.preventDefault();
  $("save").disabled = $("note").disabled = true;
  show("working", "Saving…");
  let result;
  try {
    result = await chrome.runtime.sendMessage({ type: "save", tabId: tab.id, note: $("note").value.trim().toWellFormed(), key });
  } catch {
    result = { ok: false, error: "The save was interrupted. Try again." };
  }
  if (!result.ok) {
    show("failed", `Not saved. ${result.error}`);
    $("save").disabled = $("note").disabled = false;
    $("save").textContent = "Try again";
    (result.settings ? $("settings") : $("save")).focus();
    return;
  }
  $("form").hidden = true;
  const full = result.item.kind === "article";
  $("page").textContent = result.item.title;
  if (full) show("saved", result.item.note ? "Saved with your note." : "Saved.");
  else show("partial", "Only the link was saved. Tailread did not find a full article on this page.");
  $("open").textContent = full ? "Read in Tailread" : "Open library";
  $("open").href = result.link;
  $("open").hidden = false;
  $("open").focus();
});

if (await savedHub()) $("save").disabled = false;
else show("failed", "Add your hub address in Settings first.");
