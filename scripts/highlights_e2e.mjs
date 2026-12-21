#!/usr/bin/env node
// Checks highlights and passage notes, in the reader and on the Highlights page, in a throwaway
// Chrome profile against a disposable local hub.
// Usage: node scripts/highlights_e2e.mjs [folder for screenshots]   (set CHROME to use another Chrome binary)
import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { attach, buildHub, cleanup, passed, startChrome, startHub, until } from "./browser.mjs";

const shots = process.argv[2];

try {
  buildHub();
  const base = `http://127.0.0.1:${(await startHub("data")).port}`;
  const api = async (method, path, body) => {
    const response = await fetch(base + path, { method, headers: { "Content-Type": "application/json" }, body: body && JSON.stringify(body) });
    assert.ok(response.ok, `${method} ${path}: ${response.status}`);
    return response.json();
  };
  const add = (title, text) => api("POST", "/v1/items", { title, text, source_agent: "Harbor notes" });
  const filler = "The tide tables were printed in a small blue book that every keeper carried. ".repeat(6);
  const harbor = await add("Keeping a harbor light", `The lamp was lit at dusk. A keeper wrote down the hour, the weather and the oil that was left. The same words come back here.

Every evening the same words come back again. A [linked passage](https://example.org/oil) sits in this sentence, and so does \`lamp --trim\`.

- Clean the glass
- Fill the oil

| Lamp | Oil |
| --- | --- |
| North | 4 liters |
| South | 6 liters |

\`\`\`
func trim(lamp int) {
    return lamp
}
\`\`\`

## Winter

${`${filler}\n\n`.repeat(14)}The last lamp was dark by spring.

${`${filler}\n\n`.repeat(3)}`);
  const pier = await add("Notes on an old pier", "The pier was built on oak piles. Oak lasts long under water.\n\nStorms took the far end twice.");
  const saved = async (item = harbor) => (await api("GET", `/v1/items/${item.id}/highlights`)).highlights;

  const cdp = await startChrome();
  const problems = [];
  cdp.on("Log.entryAdded", ({ entry }) => entry.level === "error" && !/ERR_FAILED|ERR_CONNECTION_FAILED|status of 50/.test(entry.text) && problems.push(entry.text));
  cdp.on("Runtime.exceptionThrown", ({ exceptionDetails }) => problems.push(exceptionDetails.exception?.description ?? exceptionDetails.text));
  cdp.on("Network.requestWillBeSent", ({ request }) => /^https?:/.test(request.url) && !request.url.startsWith(base) && problems.push(`outside request: ${request.url}`));
  // Requests pause here while a rule is set. It returns "fail", "drop the answer" or nothing.
  let rule;
  cdp.on("Fetch.requestPaused", async ({ requestId, request, responseStatusCode }, sessionId) => {
    const verdict = rule?.(request);
    const fail = verdict === "fail" || (verdict === "drop the answer" && responseStatusCode);
    await cdp(fail ? "Fetch.failRequest" : "Fetch.continueRequest", fail ? { requestId, errorReason: "ConnectionFailed" } : { requestId }, sessionId).catch(() => {});
  });

  let page;
  const run = (expression) => page.evaluate(expression);
  const screen = (width, height, mobile = false) => page.send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: shots ? 2 : 1, mobile });
  const theme = (value) => page.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value }] });
  const device = async () => {
    const { browserContextId } = await cdp("Target.createBrowserContext");
    await cdp("Browser.grantPermissions", { browserContextId, permissions: ["clipboardReadWrite", "clipboardSanitizedWrite"] });
    const { targetId } = await cdp("Target.createTarget", { url: "about:blank", browserContextId });
    const made = await attach(cdp, targetId);
    for (const domain of ["Page", "Runtime", "Log", "Network"]) await made.send(`${domain}.enable`);
    await made.send("Emulation.setFocusEmulationEnabled", { enabled: true });
    await made.send("Fetch.enable", { patterns: ["Request", "Response"].map((requestStage) => ({ urlPattern: "*/v1/*", requestStage })) });
    page = made;
    await screen(1280, 900);
    return made;
  };
  const frame = () => run("new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))");
  const settled = async () => {
    await until("the page", () => run(`document.readyState === "complete" && !window.stale`));
    await frame();
  };
  const open = async (path) => {
    await run("window.stale = true");
    await page.send("Page.navigate", { url: path.startsWith("http") ? path : base + path });
    await settled();
  };
  const read = async (item = harbor, count) => {
    await open(`/read/${item.id}`);
    count ??= (await saved(item)).length;
    await until(`${count} highlights`, async () => (await run(`new Set([...document.querySelectorAll(".hl-open")].map((b) => b.dataset.id)).size`)) === count);
  };
  const keys = { Tab: 9, Enter: 13, Escape: 27, " ": 32 };
  const press = async (key, modifiers = 0) => {
    const text = { Enter: "\r", " ": " " }[key];
    const event = { key, code: key === " " ? "Space" : key, windowsVirtualKeyCode: keys[key], modifiers };
    await page.send("Input.dispatchKeyEvent", { ...event, type: text ? "keyDown" : "rawKeyDown", text });
    await page.send("Input.dispatchKeyEvent", { ...event, type: "keyUp" });
    await frame();
  };
  const type = (text) => page.send("Input.insertText", { text });
  const mouse = (type, x, y, buttons = 0) => page.send("Input.dispatchMouseEvent", { type, x, y, button: type === "mouseMoved" && !buttons ? "none" : "left", buttons, clickCount: 1 });
  const tap = async (x, y) => {
    await page.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
    await page.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await frame();
  };
  const clickAt = async (x, y) => {
    await mouse("mousePressed", x, y, 1);
    await mouse("mouseReleased", x, y);
    await frame();
  };
  // Finds a range by its first and last words. nth picks a repeated passage.
  const locate = `window.findWords = (from, to = from, nth = 0) => {
    const nodes = []; let text = "";
    const walk = document.createTreeWalker(document.querySelector(".prose"), NodeFilter.SHOW_TEXT);
    while (walk.nextNode()) { nodes.push([walk.currentNode, text.length]); text += walk.currentNode.data; }
    let at = -1; for (let k = 0; k <= nth; k++) at = text.indexOf(from, at + 1);
    const end = text.indexOf(to, at) + to.length;
    if (at < 0) throw Error("no " + from);
    const spot = (offset, atEnd) => { const [node, start] = nodes.findLast(([, start]) => atEnd ? start < offset : start <= offset); return [node, offset - start]; };
    const range = document.createRange(); range.setStart(...spot(at)); range.setEnd(...spot(end, true)); return range; }`;
  const choose = async (from, to, nth = 0) => {
    await run(`${locate}; (() => { const r = findWords(${JSON.stringify(from)}, ${JSON.stringify(to ?? from)}, ${nth}); r.startContainer.parentElement.scrollIntoView({ block: "center" }); getSelection().removeAllRanges(); getSelection().addRange(r); })()`);
    await barShown();
  };
  const barShown = () => until("the bar", () => run(`!document.querySelector(".hl-bar").hidden`));
  const barHidden = () => until("the bar to go", () => run(`document.querySelector(".hl-bar").hidden`));
  const middle = (expression) => run(`(() => { const r = (${expression}).getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2]; })()`);
  const button = (scope, label) => `[...document.querySelectorAll(${JSON.stringify(scope + " button")})].find((b) => b.textContent === ${JSON.stringify(label)})`;
  const pushButton = async (scope, label, how = clickAt) => how(...(await middle(button(scope, label))));
  const text = (selector) => run(`document.querySelector(${JSON.stringify(selector)})?.innerText.trim() ?? ""`);
  const cardOpen = () => run(`!document.querySelector(".hl-card").hidden`);
  const painted = (id) => run(`[...document.querySelectorAll('mark.hl[data-ids~="${id}"]')].map((m) => m.textContent)`);
  const markOf = (id) => `document.querySelector('mark.hl[data-ids~="${id}"]')`;
  const shoot = async (name) => shots && writeFileSync(join(shots, `${name}.png`), Buffer.from((await page.send("Page.captureScreenshot")).data, "base64"));
  const highlight = async (...words) => {
    const before = (await saved()).length;
    await choose(...words);
    await pushButton(".hl-bar", "Highlight");
    await barHidden();
    const now = await saved();
    assert.equal(now.length, before + 1);
    return now.at(-1);
  };

  // Mouse: drag over a sentence, then highlight it.
  const laptop = await device();
  await theme("light");
  await read();
  const drag = await run(`${locate}; (() => { const r = findWords("A keeper wrote", "the weather").getClientRects(); const a = r[0], b = r[r.length - 1]; return [a.left + 1, a.top + a.height / 2, b.right - 1, b.top + b.height / 2]; })()`);
  await mouse("mouseMoved", drag[0], drag[1]);
  await mouse("mousePressed", drag[0], drag[1], 1);
  await mouse("mouseMoved", (drag[0] + drag[2]) / 2, drag[3], 1);
  await new Promise((done) => setTimeout(done, 300));
  assert.equal(await run(`document.querySelector(".hl-bar").hidden`), true, "no bar while dragging");
  await mouse("mouseMoved", drag[2], drag[3], 1);
  await mouse("mouseReleased", drag[2], drag[3]);
  await barShown();
  assert.deepEqual(await run(`[...document.querySelectorAll(".hl-bar button")].map((b) => b.textContent)`), ["Highlight", "Add note", "Copy"]);
  await pushButton(".hl-bar", "Copy");
  await until("copying", async () => (await text(".hl-bar p")) === "Copied.");
  assert.equal(await run("navigator.clipboard.readText()"), "A keeper wrote down the hour, the weather");
  await pushButton(".hl-bar", "Highlight");
  await barHidden();
  const [keeper] = await saved();
  assert.deepEqual([keeper.text, await painted(keeper.id)], ["A keeper wrote down the hour, the weather", ["A keeper wrote down the hour, the weather"]]);
  assert.equal(await run("getSelection().isCollapsed"), true);
  passed("mouse selection, copy and highlight");

  // A repeated phrase goes to the place that was selected.
  const repeated = await highlight("the same words come back", undefined, 0);
  const where = () => run(`${markOf(repeated.id)}.closest("p").textContent.slice(0, 13)`);
  assert.equal(await where(), "Every evening");
  await run("localStorage.setItem('size', 'huge'); localStorage.setItem('font', 'mono')");
  await read();
  assert.equal(await where(), "Every evening");
  await run("localStorage.clear()");
  passed("a repeated phrase stays in place after a reload with another font and size");

  // Across paragraphs, a link, a list, a table and code. The structure stays the same.
  const shape = () => run(`(() => { const p = document.querySelector(".prose").cloneNode(true); p.querySelectorAll(".hl-open").forEach((b) => b.remove()); p.querySelectorAll("mark").forEach((m) => m.replaceWith(...m.childNodes)); p.normalize(); return p.innerHTML; })()`);
  const before = await shape();
  const wide = await highlight("sits in this", "return lamp");
  const parts = await painted(wide.id);
  assert.equal(parts.join("").replace(/\s/g, ""), wide.text.replace(/\s/g, ""));
  for (const want of ["lamp --trim", "Fill the oil", "6 liters"]) assert.ok(parts.includes(want), want);
  assert.equal(await shape(), before);
  assert.deepEqual(await run(`["pre", "td", "li", "code"].map((s) => !!document.querySelector(".prose " + s + " mark"))`), [true, true, true, true]);
  assert.equal(await run(`document.querySelectorAll(":is(table, thead, tbody, tr, ul) > mark").length`), 0);
  assert.match(wide.text, /North\s+4 liters/);
  passed("one highlight across paragraphs, code, a list and a table");

  // Links keep working and keep their look. A highlight that is only a link has a visible button.
  const linked = await highlight("linked passage");
  assert.deepEqual(await run(`(() => { const a = document.querySelector(".prose a"), m = a.querySelector("mark"); return [getComputedStyle(m).color === getComputedStyle(a).color, getComputedStyle(a).textDecorationLine, ${`document.querySelector('.hl-open[data-id="${linked.id}"]')`}.offsetWidth > 20]; })()`), [true, "underline", true]);
  await run(`document.querySelector(".prose a").addEventListener("click", (e) => { window.followed = true; e.preventDefault(); }, { once: true })`);
  await clickAt(...(await middle(markOf(linked.id))));
  assert.deepEqual([await run("window.followed"), await cardOpen()], [true, false]);
  passed("a highlighted link still works");

  // Overlap: each stays its own. The shortest one under the pointer opens.
  const inner = await highlight("so does");
  const partly = await highlight("does lamp", "lamp --trim");
  assert.equal((await painted(inner.id)).join("").trim(), "so does");
  assert.equal((await painted(partly.id)).join(""), "does lamp --trim");
  await clickAt(...(await middle(markOf(inner.id))));
  assert.equal(await run(`document.querySelector('.hl-open[aria-expanded]').dataset.id`), inner.id);
  await press("Escape");
  // The very same passage again opens the one that is there.
  const total = (await saved()).length;
  await choose("so does");
  await pushButton(".hl-bar", "Highlight");
  assert.deepEqual([await cardOpen(), (await saved()).length], [true, total]);
  await press("Escape");
  await clickAt(...(await middle(markOf(inner.id))));
  await pushButton(".hl-card", "Delete");
  await until("the notice", async () => /deleted/.test(await text(".notice")));
  assert.equal((await painted(partly.id)).join(""), "does lamp --trim");
  assert.equal((await painted(wide.id)).join("").replace(/\s/g, ""), wide.text.replace(/\s/g, ""));
  passed("overlapping highlights stay separate");

  // Undo brings back the same one.
  await pushButton(".notice", "Undo");
  await until("the highlight", async () => (await painted(inner.id)).length);
  assert.deepEqual((await saved()).find((h) => h.id === inner.id), inner);
  assert.equal(await run(`document.activeElement.dataset.id`), inner.id);
  passed("delete and undo in the article");

  // Add note, cancelled: nothing is saved and the passage is as before.
  const count = (await saved()).length;
  await choose("The lamp was lit at dusk.");
  await pushButton(".hl-bar", "Add note");
  assert.equal(await run("document.activeElement.tagName"), "TEXTAREA");
  assert.equal(await run(`document.querySelectorAll("mark.fresh").length`), 1);
  await type("Never mind");
  await press("Escape");
  assert.deepEqual([await cardOpen(), await run(`document.querySelector(".hl-card textarea").value`)], [true, "Never mind"]);
  assert.match(await text(".hl-card .trouble"), /not saved/);
  await pushButton(".hl-card", "Cancel");
  assert.deepEqual([await cardOpen(), await run(`document.querySelectorAll("mark.fresh").length`), (await saved()).length], [false, 0, count]);
  assert.equal(await run("getSelection().toString()"), "The lamp was lit at dusk.");
  assert.equal(await run("document.activeElement.textContent"), "Add note");
  await press("Escape");
  passed("cancelling a new note leaves nothing behind");

  // Keyboard: Tab reaches the bar, the note is saved, and Escape returns to the highlight.
  await choose("The lamp was lit at dusk.");
  await press("Tab");
  assert.equal(await run("document.activeElement.textContent"), "Highlight");
  await press("Tab");
  await press("Enter");
  await type("Dusk differs by season.");
  await press("Tab");
  await press("Enter");
  await until("the note", async () => (await saved()).some((h) => h.note));
  await until("the card", async () => (await text(".hl-card .words")) === "Dusk differs by season.");
  const noted = (await saved()).at(-1);
  await press("Escape");
  assert.deepEqual([await cardOpen(), await run("document.activeElement.dataset.id")], [false, noted.id]);
  assert.match(await run("document.activeElement.ariaLabel"), /^Highlight with a note: The lamp was lit/);
  await press("Enter");
  assert.equal(await cardOpen(), true);
  await press("Tab");
  assert.equal(await run("document.activeElement.ariaLabel"), "Edit note");
  await press("Enter");
  await run(`document.activeElement.select()`);
  await type("Dusk moves.");
  await press("Tab");
  await press("Enter");
  await until("the edit", async () => (await saved()).at(-1).note === "Dusk moves.");
  await press("Escape");
  await press("Tab"); // on to the next highlight, which shows its focus on the passage
  assert.equal(await run(`${markOf(keeper.id)}.classList.contains("on")`), true);
  passed("everything by keyboard");

  // Colors, with every text color, in both themes.
  const channels = (c) => c.match(/[\d.]+/g).slice(0, 3).map(Number);
  const luminance = (c) => channels(c).map((v) => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4)).reduce((sum, v, k) => sum + v * [0.2126, 0.7152, 0.0722][k], 0);
  const contrast = (a, b) => (Math.max(luminance(a), luminance(b)) + 0.05) / (Math.min(luminance(a), luminance(b)) + 0.05);
  let lowest = Infinity;
  for (const mode of ["light", "dark"]) {
    await theme(mode);
    for (const color of ["default", "strong", "soft", "brown", "green", "plum"]) {
      await run(`document.documentElement.dataset.color = "${color}"`);
      const seen = await run(`[...document.querySelectorAll("mark.hl")].map((m) => { const s = getComputedStyle(m); return [s.color, s.backgroundColor]; })`);
      for (const [ink, back] of seen) {
        lowest = Math.min(lowest, contrast(ink, back));
        assert.ok(contrast(ink, back) >= 4.5, `${color} in ${mode}: ${ink} on ${back}`);
      }
      assert.notEqual(seen[0][1], await run("getComputedStyle(document.body).backgroundColor"));
    }
  }
  await run(`document.documentElement.dataset.color = "default"`);
  await theme("light");
  passed("readable with every text color", `lowest contrast ${lowest.toFixed(2)}`);

  // Failed saves. Nothing looks saved, the words stay, and trying again makes one highlight.
  const steady = (await saved()).length;
  rule = ({ method }) => method === "POST" && "fail";
  await choose("Clean the glass");
  await pushButton(".hl-bar", "Highlight");
  await until("the problem", async () => /Not saved\. The hub could not be reached/.test(await text(".hl-bar p")));
  assert.deepEqual([await run(`new Set([...document.querySelectorAll(".hl-open")].map((b) => b.dataset.id)).size`), (await saved()).length], [steady, steady]);
  rule = ({ method }) => method === "POST" && "drop the answer"; // the hub saves, but the page never hears it
  await pushButton(".hl-bar", "Highlight");
  await until("the second problem", async () => (await saved()).length === steady + 1 && /Not saved/.test(await text(".hl-bar p")));
  rule = undefined;
  await pushButton(".hl-bar", "Highlight");
  await barHidden();
  assert.equal((await saved()).length, steady + 1);
  passed("a highlight that could not be saved, tried again without a duplicate");

  rule = ({ method }) => method === "POST" && "drop the answer";
  await choose("Fill the oil");
  await pushButton(".hl-bar", "Add note");
  await type("Twice a week");
  await pushButton(".hl-card", "Save note");
  await until("the problem", async () => /Not saved.*still here/.test(await text(".hl-card .trouble")));
  assert.equal(await run(`document.querySelector(".hl-card textarea").value`), "Twice a week");
  rule = ({ url }) => url.includes("/v1/") && "fail";
  await type(", or more");
  await pushButton(".hl-card", "Save note");
  await until("the second problem", async () => /Not saved.*still here/.test(await text(".hl-card .trouble")));
  rule = undefined;
  // Even a page that goes away keeps the words.
  cdp.on("Page.javascriptDialogOpening", (_, sessionId) => cdp("Page.handleJavaScriptDialog", { accept: true }, sessionId));
  await open(`/read/${harbor.id}`);
  await until("the offer", async () => /was not saved/.test(await text(".notice")));
  await pushButton(".notice", "Open it");
  assert.equal(await run(`document.querySelector(".hl-card textarea").value`), "Twice a week, or more");
  await pushButton(".hl-card", "Save note");
  await until("the note", async () => (await saved()).at(-1).note === "Twice a week, or more");
  assert.equal((await saved()).length, steady + 2);
  await until("the card", async () => (await text(".hl-card .words")) === "Twice a week, or more");
  assert.equal(await run(`localStorage.getItem("unsaved:" + location.pathname)`), null);
  await press("Escape");
  passed("a note that could not be saved survives failures and a reload");

  rule = ({ method }) => method === "DELETE" && "fail";
  await run(`document.querySelector('.hl-open[data-id="${noted.id}"]').click()`);
  await pushButton(".hl-card", "Delete");
  await until("the problem", async () => /Not deleted/.test(await text(".hl-card .trouble")));
  assert.ok((await painted(noted.id)).length);
  rule = undefined;
  await press("Escape");
  passed("a failed delete says so");

  // Reload and a second browser.
  const all = await saved();
  await read();
  const marked = () => run(`[...document.querySelectorAll("mark.hl")].map((m) => m.dataset.ids + m.textContent)`);
  const here = await marked();
  const other = await device();
  await theme("dark");
  await read();
  assert.deepEqual(await marked(), here);
  await run(`document.querySelector('.hl-open[data-id="${noted.id}"]').click()`);
  await pushButton(".hl-card", "Edit");
  await run(`document.activeElement.select()`);
  await type("From the other browser");
  await pushButton(".hl-card", "Save note");
  await until("the note", async () => (await saved()).some((h) => h.note === "From the other browser"));
  page = laptop;
  await run(`document.dispatchEvent(new Event("visibilitychange"))`); // the owner returns to this tab
  await new Promise((done) => setTimeout(done, 200));
  await run(`document.querySelector('.hl-open[data-id="${noted.id}"]').click()`);
  assert.equal(await text(".hl-card .words"), "From the other browser");
  assert.equal(all.length, (await saved()).length);
  await press("Escape");
  await other.close();
  passed("reload and a second browser");

  // The Highlights page.
  const oak = await api("POST", `/v1/items/${pier.id}/highlights`, { text: "Oak lasts long under water.", prefix: "oak piles. ", suffix: "Storms took", note: "Ask about the piles <b>" });
  await api("POST", `/v1/items/${pier.id}/highlights`, { text: "words that are not in the article" });
  await open("/library");
  await run(`[...document.querySelectorAll("nav a")].at(-1).click()`);
  await until("the page", () => run(`location.pathname === "/highlights" && document.readyState === "complete"`));
  assert.deepEqual(await run(`[...document.querySelectorAll(".source h2")].map((h) => h.textContent)`), ["Notes on an old pier", "Keeping a harbor light"]);
  assert.match(await text(".quote .lost"), /no longer be found/);
  assert.equal(await text(".quote time"), "Today");
  const search = async (words) => {
    await run(`(() => { const e = document.querySelector("input[type=search]"); e.focus(); e.select(); })()`);
    await type(words);
    await until("results", () => run(`new URL(location.href).searchParams.get("q") === ${JSON.stringify(words)}`));
    await frame();
  };
  await search("pil");
  assert.deepEqual(await run(`[...document.querySelectorAll(".quote")].map((q) => q.dataset.highlight)`), [oak.id]);
  assert.equal(await text(".remark mark"), "piles");
  await search("nothing-here");
  assert.match(await text(".empty"), /No highlights match/);
  await open("/highlights?notes=1");
  assert.equal(await run(`document.querySelectorAll(".quote").length`), 3);
  passed("grouped list, search and the notes filter");

  // Editing there: a failure keeps the words, a success shows the note. A search asks about it.
  const listed = (id) => `document.querySelector('[data-highlight="${id}"]')`;
  await run(`${listed(oak.id)}.querySelector(".annotate summary").click(); ${listed(oak.id)}.querySelector("textarea").select()`);
  await type("Ask in spring");
  rule = ({ method }) => method === "PATCH" && "fail";
  await run(`${listed(oak.id)}.querySelector("form button").click()`);
  await until("the problem", async () => /Not saved.*still here/.test(await run(`${listed(oak.id)}.querySelector(".trouble").textContent`)));
  assert.deepEqual(await run(`[${listed(oak.id)}.querySelector("textarea").value, ${listed(oak.id)}.querySelector(".remark span").textContent]`), ["Ask in spring", "Ask about the piles <b>"]);
  rule = undefined;
  await run(`(() => { const e = document.querySelector("input[type=search]"); e.focus(); })()`);
  await type("spring");
  await until("the question", () => run(`!document.querySelector(".prompt").hidden`));
  await run("window.stale = true");
  await run(`${button(".prompt", "Save and search")}.click()`);
  await settled();
  assert.deepEqual([(await saved(pier))[0].note, await text(".remark mark")], ["Ask in spring", "spring"]);
  await run(`${listed(oak.id)}.querySelector(".annotate summary").click(); ${listed(oak.id)}.querySelector("textarea").select()`);
  await type("Ask in May");
  await run(`${listed(oak.id)}.querySelector("form button").click()`);
  await until("the note", async () => (await run(`${listed(oak.id)}.querySelector(".remark").textContent`)) === "Note: Ask in May");
  assert.equal(await run(`${listed(oak.id)}.querySelector(".annotate").open`), false);
  passed("notes on the Highlights page");

  // Delete and undo there.
  await open("/highlights");
  await run(`${listed(oak.id)}.querySelector("[data-act=delete]").click()`);
  await until("the notice", async () => /deleted/.test(await text(".notice")));
  assert.deepEqual([(await saved(pier)).length, await text(".source .total"), await run(`${listed(oak.id)}.checkVisibility()`)], [1, "1 highlight", false]);
  await pushButton(".notice", "Undo");
  await until("the highlight", () => run(`${listed(oak.id)}.checkVisibility()`));
  assert.deepEqual([(await saved(pier)).length, await text(".source .total")], [2, "2 highlights"]);
  passed("delete and undo on the Highlights page");

  // Open in article goes to the passage without moving the saved reading position.
  const far = await api("POST", `/v1/items/${harbor.id}/highlights`, { text: "The last lamp was dark by spring.", prefix: "every keeper carried. " });
  await fetch(`${base}/read/${harbor.id}/position`, { method: "POST", body: "1500" });
  const progress = async () => (await api("GET", "/v1/search")).items.find((i) => i.id === harbor.id).progress;
  await open("/highlights");
  await run("window.stale = true");
  await run(`${listed(far.id)}.querySelector(".open").click()`);
  await settled();
  await until("the passage", () => run(`(() => { const r = ${markOf(far.id)}?.getBoundingClientRect(); return r?.top > 100 && r.bottom < innerHeight; })()`));
  assert.equal(await run("document.activeElement.dataset.id"), far.id);
  await new Promise((done) => setTimeout(done, 1600));
  assert.equal(await progress(), 1500);
  await mouse("mouseMoved", 640, 450);
  await page.send("Input.dispatchMouseEvent", { type: "mouseWheel", x: 640, y: 450, deltaX: 0, deltaY: 150 });
  await until("the new position", async () => (await progress()) > 5000);
  assert.equal(await run("location.hash"), "");
  assert.equal(await text(".tools .bar > a"), "Highlights");
  passed("Open in article shows the exact passage and keeps the reading position until you read on");
  await api("DELETE", `/v1/highlights/${far.id}`);

  // Touch at phone width. The bar is at the bottom, and a tap on it works without the selection.
  await device();
  await screen(390, 844, true);
  await page.send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 1 });
  await theme("light");
  await read();
  const fits = () => run("document.documentElement.scrollWidth <= innerWidth");
  await tap(...(await middle(`document.querySelector(".reader > h1")`)));
  await choose("the oil that was left");
  const box = await run(`(() => { const r = document.querySelector(".hl-bar").getBoundingClientRect(); return [innerHeight - r.bottom, r.left, innerWidth - r.right, document.querySelector(".hl-bar button").offsetHeight]; })()`);
  assert.deepEqual(box, [12, 12, 12, 52]);
  const [x, y] = await middle(button(".hl-bar", "Highlight"));
  await page.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
  await run("getSelection().removeAllRanges()"); // as some phones do
  await new Promise((done) => setTimeout(done, 300));
  await page.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
  await barHidden();
  const touched = (await saved()).at(-1);
  assert.equal(touched.text, "the oil that was left");
  await run(`${markOf(touched.id)}.scrollIntoView({ block: "center" })`);
  await tap(...(await middle(markOf(touched.id))));
  assert.deepEqual([await cardOpen(), await text(".hl-card .words"), await fits()], [true, "No note.", true]);
  await pushButton(".hl-card", "Delete", tap);
  await until("the notice", async () => /deleted/.test(await text(".notice")));
  assert.equal(await fits(), true);
  await open("/highlights");
  assert.equal(await fits(), true);
  passed("touch at phone width");

  if (shots) {
    for (const h of await saved()) if (![keeper.id, noted.id, linked.id].includes(h.id)) await api("DELETE", `/v1/highlights/${h.id}`);
    for (const h of await saved(pier)) if (h.id !== oak.id) await api("DELETE", `/v1/highlights/${h.id}`);
    await api("PATCH", `/v1/highlights/${noted.id}`, { note: "Dusk moves by almost four hours over the year. Check the winter log." });
    const gone = await add("The closed ferry line", "The ferry ran until the bridge opened.");
    await api("POST", `/v1/items/${gone.id}/highlights`, { text: "until the bridge opened" });
    await api("DELETE", `/v1/items/${gone.id}`);
    for (const [name, mode, width, height, mobile] of [["desktop-light", "light", 1280, 900, false], ["desktop-dark", "dark", 1280, 900, false], ["phone", "light", 390, 844, true]]) {
      await device();
      await screen(width, height, mobile);
      if (mobile) await page.send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 1 });
      await theme(mode);
      await read();
      await choose("Every evening the same words come back again.");
      await run("scrollTo(0, 0)");
      if (!mobile) {
        await run("getSelection().removeAllRanges()");
        await barHidden();
        await run(`getSelection().addRange(findWords("Every evening the same words come back again."))`);
        await barShown();
      }
      await frame();
      await shoot(`bar-${name}`);
      await run("getSelection().removeAllRanges()");
      await barHidden();
      await run(`document.querySelector('.hl-open[data-id="${noted.id}"]').click()`);
      await frame();
      await shoot(`note-${name}`);
      await open("/highlights");
      await shoot(`highlights-${name}`);
    }
  }
  assert.deepEqual(problems, []);
  passed("no errors, no blocked content and no outside requests");
  console.log("All highlight checks passed.");
} finally {
  for (const step of cleanup.reverse()) await step();
}
