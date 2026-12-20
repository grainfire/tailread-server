import { checkHub, parseHub, permissionFor, savedHub } from "./hub.js";

const $ = (id) => document.getElementById(id);
let current = await savedHub();
$("hub").value = current;

function show(kind, text) {
  $("status").className = kind;
  $("status").textContent = text;
  $("status").hidden = false;
}

async function save() {
  const hub = parseHub($("hub").value);
  // Chrome only shows this prompt straight after a click, so ask before any other work.
  if (!(await chrome.permissions.request(permissionFor(hub)))) {
    show("failed", "Not saved. Tailread needs your permission to reach this address.");
    return;
  }
  await chrome.storage.local.set({ hub });
  if (current && current !== hub) await chrome.permissions.remove(permissionFor(current)).catch(() => {});
  current = $("hub").value = hub;
  show("working", "Address saved. Checking the hub…");
  try {
    await checkHub(hub);
    show("saved", "Address saved. Your hub is ready.");
  } catch (error) {
    show("partial", `Address saved, but the check failed. ${error.message}`);
  }
}

$("form").addEventListener("submit", async (event) => {
  event.preventDefault();
  $("save").disabled = true;
  try {
    await save();
  } catch (error) {
    show("failed", `Not saved. ${error.message}`);
  }
  $("save").disabled = false;
});
$("save").disabled = false; // ready for input
