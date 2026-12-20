// Everything that talks to the hub. An error thrown here carries a message meant for the user.

export class HubError extends Error {
  constructor(message, settings = false) {
    super(message);
    this.settings = settings; // true when the Settings page is where to fix it
  }
}

// Returns the hub's origin, or throws when the address cannot be used.
export function parseHub(input) {
  let value = input.trim();
  if (!value) throw new HubError("Enter your hub address.", true);
  if (!value.includes("://")) value = "https://" + value;
  let url;
  try {
    url = new URL(value);
  } catch {
    throw new HubError("That is not a valid address.", true);
  }
  const loopback = url.hostname === "localhost" || url.hostname === "127.0.0.1";
  if (url.protocol !== "https:" && !(url.protocol === "http:" && loopback)) {
    throw new HubError("Use an https:// address. Plain http:// works only for localhost.", true);
  }
  if (url.username || url.password) throw new HubError("Remove the username and password from the address.", true);
  return url.origin;
}

export const permissionFor = (hub) => ({ origins: [hub + "/*"] });

export async function savedHub() {
  const { hub = "" } = await chrome.storage.local.get("hub");
  return hub;
}

async function request(hub, path, options = {}) {
  if (!(await chrome.permissions.contains(permissionFor(hub)))) {
    throw new HubError("Chrome no longer allows Tailread to reach your hub. Open Settings and save the address again.", true);
  }
  try {
    return await fetch(hub + path, {
      ...options,
      cache: "no-store",
      credentials: "omit",
      redirect: "error", // never carry a page to a different address
      signal: AbortSignal.timeout(options.method === "POST" ? 60_000 : 10_000),
    });
  } catch (error) {
    if (error.name === "TimeoutError") throw new HubError(`The hub at ${hub} took too long to answer. Try again.`);
    throw new HubError(`Could not reach the hub at ${hub}. Check that Tailscale is connected and the hub is running.`);
  }
}

async function rejection(response) {
  let detail = "";
  try {
    detail = String((await response.json()).error ?? "");
  } catch {
    // Not a hub error. The status code picks the message.
  }
  switch (response.status) {
    case 400:
      if (detail === "invalid request body") {
        return new HubError("This hub is too old to accept pages from Chrome. Update the hub, then try again.");
      }
      break;
    case 403:
      return detail
        ? new HubError("The hub refused this device. Sign in to Tailscale with the hub owner’s account, then try again.")
        : new HubError("The hub blocked a request from this extension. Update the hub, then try again.");
    case 404:
    case 405:
      return new HubError("No Tailread hub was found at this address. Check it in Settings.", true);
    case 413:
      return new HubError("This page is too large for the hub to save.");
    case 422:
      return new HubError("The hub cannot save pages from this address. Only public web pages are supported.");
    case 502:
    case 503:
    case 504:
      return new HubError("This address answered, but the hub behind it is not running.");
  }
  return new HubError(`The hub could not save this page (${response.status}${detail && `: ${detail}`}).`);
}

// Hubs without GET /v1/hub answer 404, so fall back to the headers of the item list.
export async function checkHub(hub) {
  let response = await request(hub, "/v1/hub");
  if (response.status === 404) response = await request(hub, "/v1/items", { method: "HEAD" });
  if (response.status === 403) {
    throw new HubError("The hub refused this device. Sign in to Tailscale with the hub owner’s account, then try again.");
  }
  if (!response.ok) throw await rejection(response);
  if (!response.headers.get("Content-Type")?.startsWith("application/json")) {
    throw new HubError("Something answered at this address, but it is not a Tailread hub.", true);
  }
}

export async function saveItem(hub, item) {
  const response = await request(hub, "/v1/items", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(item),
  });
  if (!response.ok) throw await rejection(response);
  let saved;
  try {
    saved = await response.json();
  } catch {
    // Handled below.
  }
  if (!saved?.id) throw new HubError("Something answered at this address, but it is not a Tailread hub.", true);
  return saved;
}
