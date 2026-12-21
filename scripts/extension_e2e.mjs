#!/usr/bin/env node
// Drives the real extension in a throwaway Chrome profile against a disposable local hub.
// Usage: node scripts/extension_e2e.mjs   (set CHROME to use another Chrome binary)
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { cpSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";

const root = join(import.meta.dirname, "..");
const tmp = mkdtempSync(join(tmpdir(), "tailread-e2e-"));
const cleanup = [() => rmSync(tmp, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 })];
const owner = "owner@example.com";
const paragraph = (text) => `<p>${`${text} This sentence makes the paragraph long enough to be read as an article. `.repeat(4)}</p>`;

async function until(what, check, ms = 15_000) {
  const end = Date.now() + ms;
  for (;;) {
    let problem;
    try {
      const value = await check();
      if (value) return value;
    } catch (error) {
      problem = error; // a page may still be loading
    }
    if (Date.now() > end) throw new Error(`timed out waiting for ${what}`, { cause: problem });
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
}

async function serve(handler) {
  const server = http.createServer(handler);
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const stop = () => (server.closeAllConnections(), server.close());
  cleanup.push(stop);
  return { port: server.address().port, stop };
}

async function startHub(name, ...options) {
  const child = spawn(join(tmp, "tailread"), ["serve", "-port", "0", "-data", join(tmp, name), ...options], { stdio: ["ignore", "ignore", "pipe"] });
  cleanup.push(() => child.kill());
  for await (const line of createInterface({ input: child.stderr })) {
    const port = line.match(/127\.0\.0\.1:(\d+)/)?.[1];
    if (port) return { port: Number(port) };
  }
  throw new Error("hub did not start");
}

async function startChrome() {
  const binary = process.env.CHROME ?? (process.platform === "darwin" ? "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" : "google-chrome-stable");
  const child = spawn(binary, [
    "--headless=new", "--remote-debugging-pipe", "--enable-unsafe-extension-debugging", "--no-first-run",
    "--no-default-browser-check", "--disable-background-networking",
    "--use-mock-keychain", `--user-data-dir=${join(tmp, "profile")}`,
    "about:blank",
  ], { stdio: ["ignore", "ignore", "ignore", "pipe", "pipe"] });
  const exited = new Promise((resolve) => child.once("exit", resolve));
  cleanup.push(async () => (child.kill(), exited));
  const waiting = new Map();
  let id = 0;
  let buffer = "";
  child.stdio[4].setEncoding("utf8").on("data", (chunk) => {
    const parts = (buffer + chunk).split("\0");
    buffer = parts.pop();
    for (const message of parts.map((part) => JSON.parse(part))) {
      const call = waiting.get(message.id);
      waiting.delete(message.id);
      if (message.error) call?.reject(new Error(`${call.method}: ${message.error.message}`));
      else call?.resolve(message.result);
    }
  });
  return (method, params = {}, sessionId) => new Promise((resolve, reject) => {
    waiting.set(++id, { resolve, reject, method });
    child.stdio[3].write(JSON.stringify({ id, method, params, sessionId }) + "\0");
  });
}

try {
  execFileSync("go", ["build", "-o", join(tmp, "tailread"), "."], { cwd: root });

  // A made-up news site. Only a signed-in reader gets the story. It also has a page whose
  // paywall hides text that is already in the document.
  const wall = `<title>Story - News</title><article>${paragraph("Teaser.")}<p>Subscribe to continue reading.</p></article>`;
  const story = `<!doctype html><title>Full story - News</title><meta property="og:title" content="Full story"><meta name="csrf-token" content="SECRET-TOKEN">
    <link rel="canonical" href="/story"><nav>Account menu</nav><article><h1>Full story</h1>${paragraph("Opening part.")}
    ${paragraph("SUBSCRIBER-ONLY ending.")}<p>See <a href="/notes?x=1">the notes</a>.</p><p style="display:none">Subscribe to continue reading.</p></article>
    <input value="SECRET-INPUT"><script>document.querySelector("article").insertAdjacentHTML("beforeend", ${JSON.stringify(paragraph("Added by script."))})</script>`;
  const soft = `<!doctype html><title>Soft wall</title><article>${paragraph("Visible part.")}${paragraph("Second visible part.")}
    <div style="display:none">${paragraph("HIDDEN-BY-CSS.")}</div><div style="visibility:hidden">${paragraph("INVISIBLE-TEXT.")}</div>
    <div style="height:60px;overflow:hidden"><p style="height:70px;margin:0">Faded edge.</p>${paragraph("CUT-OFF-TEXT.")}</div></article>`;
  const news = await serve((req, res) => {
    const signedIn = req.headers.cookie?.includes("session=reader");
    res.setHeader("Content-Type", req.url === "/file.txt" ? "text/plain" : "text/html; charset=utf-8");
    if (req.url === "/login") res.setHeader("Set-Cookie", "session=reader; HttpOnly; Path=/");
    if (req.url === "/logout") res.setHeader("Set-Cookie", "session=; Max-Age=0; Path=/");
    res.end(req.url.startsWith("/story") ? (signedIn ? story : wall) : req.url === "/soft" ? soft : req.url === "/empty" ? "<title>Empty</title><p>Hi</p>" : "ok");
  });

  // A different site from the hub at 127.0.0.1, so the extension can read it only through activeTab.
  const site = `http://localhost:${news.port}`;

  const hub = await startHub("data", "-tailscale-login", owner);

  // Stands in for Tailscale Serve: it supplies the identity header and forwards everything else unchanged.
  const seen = [];
  let identity = owner;
  const proxy = await serve((req, res) => {
    seen.push({ method: req.method, url: req.url, headers: req.headers });
    const headers = { ...req.headers };
    delete headers["tailscale-user-login"];
    if (identity) headers["tailscale-user-login"] = identity;
    const forward = http.request({ port: hub.port, host: "127.0.0.1", method: req.method, path: req.url, headers }, (answer) => {
      res.writeHead(answer.statusCode, answer.headers);
      answer.pipe(res);
    });
    req.pipe(forward);
  });
  // Stands in for an old hub that has neither GET /v1/hub nor html support.
  const checks = [];
  const other = await serve((req, res) => {
    const post = req.method === "POST";
    checks.push(`${req.method} ${req.url}`);
    res.writeHead(post ? 400 : req.url === "/v1/hub" ? 404 : 200, { "Content-Type": "application/json" });
    res.end(post ? '{"error":"invalid request body"}' : "[]");
  });
  const closed = await serve(() => {});
  closed.stop();

  const cdp = await startChrome();

  // Headless Chrome cannot click the permission prompt. This copy of the extension already holds
  // access to 127.0.0.1. Nothing else differs from the shipped folder.
  const copy = join(tmp, "extension");
  cpSync(join(root, "extension"), copy, { recursive: true });
  const manifest = JSON.parse(readFileSync(join(copy, "manifest.json")));
  assert.equal(manifest.host_permissions, undefined);
  assert.deepEqual(manifest.permissions, ["activeTab", "scripting", "storage"]);
  manifest.host_permissions = ["http://127.0.0.1/*"];
  writeFileSync(join(copy, "manifest.json"), JSON.stringify(manifest));
  const { id } = await cdp("Extensions.loadUnpacked", { path: copy });
  const extension = `chrome-extension://${id}`;

  async function attach(targetId) {
    const { sessionId } = await cdp("Target.attachToTarget", { targetId, flatten: true });
    const evaluate = async (expression) => {
      const { result, exceptionDetails } = await cdp("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true, userGesture: true }, sessionId);
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
      return result.value;
    };
    return { evaluate, targetId, close: () => cdp("Target.closeTarget", { targetId }) };
  }
  const tabs = async () => (await cdp("Target.getTargets", { filter: [{ type: "tab" }] })).targetInfos.map((t) => t.targetId);
  async function open(url) {
    const existing = await tabs();
    const { targetId } = await cdp("Target.createTarget", { url });
    const page = await attach(targetId);
    page.tabId = (await tabs()).find((tab) => !existing.includes(tab));
    await until(url, () => page.evaluate(`document.readyState === "complete" && location.href !== "about:blank"`));
    return page;
  }
  const status = (page) => until("a final status", () => page.evaluate(
    `(() => { const s = document.getElementById("status"); return s && !s.hidden && s.className !== "working" && { kind: s.className, text: s.textContent } })()`));

  async function setHub(address) {
    const page = await open(`${extension}/options.html`);
    await until("settings", () => page.evaluate(`!document.getElementById("save").disabled`));
    await page.evaluate(`document.getElementById("hub").value = ${JSON.stringify(address)}; document.getElementById("save").click()`);
    const result = await status(page);
    await page.close();
    return result;
  }
  async function openPopup(page) {
    await cdp("Target.activateTarget", { targetId: page.targetId });
    await cdp("Extensions.triggerAction", { id, targetId: page.tabId });
    const target = await until("popup", async () =>
      (await cdp("Target.getTargets", { filter: [{}] })).targetInfos.find((t) => t.url === `${extension}/popup.html`));
    const popup = await attach(target.targetId);
    await until("popup content", () => popup.evaluate(`!document.getElementById("save").disabled || !document.getElementById("status").hidden`));
    return popup;
  }
  async function save(page, note = "") {
    const popup = await openPopup(page);
    await popup.evaluate(`document.getElementById("note").value = ${JSON.stringify(note)}; document.getElementById("save").click()`);
    const result = await status(popup);
    await popup.close();
    return result;
  }
  const api = (path) => fetch(`http://127.0.0.1:${hub.port}${path}`, { headers: { "Tailscale-User-Login": owner } });
  const items = async () => (await api("/v1/items")).json();
  const body = async (item) => (await api(`/v1/items/${item.id}/body`)).text();
  const through = `http://127.0.0.1:${proxy.port}`;
  const passed = (name, detail = "") => console.log(`PASS ${name}${detail && `: ${detail}`}`);

  let page = await open(`${site}/login`);
  await page.close();
  page = await open(`${site}/story?utm_source=mail#part`);

  // Without a hub address
  let popup = await openPopup(page);
  let result = await status(popup);
  assert.match(result.text, /Add your hub address/);
  await popup.close();
  passed("missing hub address", result.text);

  // Settings
  const settings = await open(`${extension}/options.html`);
  const [command] = await settings.evaluate("chrome.commands.getAll()");
  assert.ok(command.shortcut, "Chrome did not assign the keyboard shortcut");
  await settings.close();
  passed("keyboard shortcut assigned", command.shortcut);
  result = await setHub("http://hub.example.com");
  assert.equal(result.kind, "failed");
  passed("plain http refused", result.text);
  result = await setHub(`http://127.0.0.1:${other.port}`);
  assert.equal(result.kind, "saved", result.text);
  assert.deepEqual(checks, ["GET /v1/hub", "HEAD /v1/items"]);
  passed("hub check when GET /v1/hub is 404");
  result = await save(page);
  assert.match(result.text, /too old/);
  passed("hub without html support", result.text);
  result = await setHub(`${through}/library`);
  assert.equal(result.kind, "saved", result.text);
  assert.deepEqual(seen.map((r) => `${r.method} ${r.url}`), ["GET /v1/hub"]);
  passed("hub check with GET /v1/hub");

  // Signed-in article
  const anonymous = await (await fetch(`http://127.0.0.1:${news.port}/story`)).text();
  assert.ok(anonymous.includes("Subscribe to continue reading") && !anonymous.includes("SUBSCRIBER-ONLY"));
  result = await save(page, "Read before Friday");
  assert.equal(result.kind, "saved", result.text);
  let [item] = await items();
  assert.deepEqual([item.kind, item.title, item.source_url, item.note, item.source_agent],
    ["article", "Full story", `${site}/story`, "Read before Friday", "chrome-extension"]);
  let text = await body(item);
  for (const part of ["Opening part", "SUBSCRIBER-ONLY", "Added by script", `(<${site}/notes?x=1>)`]) assert.ok(text.includes(part), `${part} missing in ${text}`);
  assert.ok(!/Subscribe to|SECRET/.test(text));
  passed("signed-in article saved in full", result.text);
  const library = await (await api("/library")).text();
  assert.ok(library.includes(`<div class="note">`) && library.includes("Read before Friday"), "note missing from the library");
  passed("extension note shown in the library");

  const request = seen.find((r) => r.method === "POST");
  console.log("INFO Chrome sent", JSON.stringify(Object.fromEntries(["origin", "sec-fetch-site", "sec-fetch-mode", "sec-fetch-dest", "cookie", "referer"].map((k) => [k, request.headers[k] ?? null]))));
  assert.equal(request.headers.origin, extension);
  passed("extension save passes CrossOriginProtection");

  // A web page must still be refused, even when the proxy vouches for the owner.
  const before = (await items()).length;
  await page.evaluate(`fetch("${through}/v1/items", { method: "POST", mode: "no-cors", body: '{"text":"forged"}' }).catch(() => {})`);
  const forged = seen.filter((r) => r.method === "POST").at(-1);
  if (forged !== request) {
    assert.equal(forged.headers["sec-fetch-site"], "cross-site");
    console.log("INFO web page sent", forged.headers.origin, forged.headers["sec-fetch-site"]);
  } else console.log("INFO Chrome stopped the web page's request before it was sent");
  const replay = await fetch(`${through}/v1/items`, { method: "POST", headers: { "Content-Type": "application/json", Origin: `${site}`, "Sec-Fetch-Site": "cross-site" }, body: '{"text":"forged"}' });
  assert.equal(replay.status, 403);
  assert.equal((await items()).length, before);
  passed("web page request refused");

  // Pages that hide or cut off text
  const softPage = await open(`${site}/soft`);
  result = await save(softPage);
  assert.equal(result.kind, "saved", result.text);
  text = await body((await items())[0]);
  assert.ok(text.includes("Second visible part"));
  assert.ok(!/HIDDEN-BY-CSS|INVISIBLE-TEXT|CUT-OFF-TEXT/.test(text), text);
  passed("text hidden by a paywall is not saved");

  // Signed out: the extension sees the wall and saves only the link.
  const signedOut = await open(`${site}/logout`);
  await signedOut.close();
  const walled = await open(`${site}/story`);
  result = await save(walled);
  assert.equal(result.kind, "partial");
  assert.equal((await items())[0].kind, "link");
  passed("signed-out paywall", result.text);
  const empty = await open(`${site}/empty`);
  result = await save(empty);
  assert.equal(result.kind, "partial");
  assert.equal((await items())[0].kind, "link");
  passed("page without an article", result.text);

  const file = await open(`${site}/file.txt`);
  result = await save(file);
  assert.match(result.text, /Only web pages/);
  passed("unsupported file", result.text);
  const internal = await open("chrome://version");
  result = await save(internal);
  assert.match(result.text, /does not let extensions/);
  passed("protected page", result.text);

  // Failures leave the library alone.
  const count = (await items()).length;
  for (const [name, login] of [["missing identity", ""], ["wrong identity", "someone@example.com"]]) {
    identity = login;
    result = await save(page);
    assert.equal(result.kind, "failed");
    assert.match(result.text, /refused this device/);
    passed(`blocked save, ${name}`, result.text);
  }
  result = await setHub(`http://127.0.0.1:${closed.port}`);
  assert.equal(result.kind, "partial");
  assert.match(result.text, /Could not reach/);
  result = await save(page);
  assert.equal(result.kind, "failed");
  assert.match(result.text, /Could not reach the hub/);
  passed("unreachable hub", result.text);
  assert.equal((await items()).length, count);
  console.log("All extension checks passed.");
} finally {
  for (const step of cleanup.reverse()) await step();
}
