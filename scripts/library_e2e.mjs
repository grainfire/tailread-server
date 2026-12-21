#!/usr/bin/env node
// Drives the web library in a throwaway Chrome profile against a disposable local hub.
// Usage: node scripts/library_e2e.mjs   (set CHROME to use another Chrome binary)
import assert from "node:assert/strict";
import { attach, buildHub, cleanup, passed, startChrome, startHub, until } from "./browser.mjs";

try {
  buildHub();
  const hub = await startHub("data");
  const base = `http://127.0.0.1:${hub.port}`;
  const api = async (method, path, body) => {
    const response = await fetch(base + path, { method, headers: { "Content-Type": "application/json" }, body: body && JSON.stringify(body) });
    assert.ok(response.ok, `${path}: ${response.status}`);
    return response.json();
  };
  const filler = "Made-up words for a long page. ".repeat(60);
  const items = {};
  for (let i = 1; i <= 30; i++) {
    const title = i === 30 ? "Tidal atlas" : `Journal ${i}`;
    items[title] = await api("POST", "/v1/items", {
      title,
      text: `# ${title}\n\n${filler}${i % 10 === 0 ? "Atlas passage." : ""}\n\n${`${filler}\n\n`.repeat(6)}`,
      tags: [`tag-${i}`, ...(i % 5 === 0 ? ["fifth"] : [])],
      note: i === 30 ? "Old note" : i === 29 ? "Long note. ".repeat(150) : "",
    });
  }
  const id = (title) => items[title].id;
  const state = async (title) => api("GET", `/v1/items/${id(title)}`);

  const cdp = await startChrome();
  const { targetId } = await cdp("Target.createTarget", { url: "about:blank" });
  const page = await attach(cdp, targetId);
  const run = page.evaluate;
  await page.send("Page.enable");
  const dialogs = [];
  cdp.on("Page.javascriptDialogOpening", ({ type }) => {
    dialogs.push(type);
    page.send("Page.handleJavaScriptDialog", { accept: false });
  });
  const phone = () => page.send("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: false });
  const settled = async (what = "the page") => {
    await until(what, () => run(`document.readyState === "complete" && !window.stale`));
    await run(`new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))`);
  };
  const open = async (path) => {
    await run("window.stale = true").catch(() => {});
    await page.send("Page.navigate", { url: base + path });
    await settled(path);
  };
  // Runs something that loads another page, then waits for that page.
  const leave = async (act) => {
    await run("window.stale = true");
    await act();
    await settled();
  };
  const keys = { Tab: 9, Enter: 13, Space: 32, Escape: 27 };
  const press = async (name, modifiers = 0) => {
    const key = name === "Space" ? " " : name;
    const text = { Space: " ", Enter: "\r" }[name];
    const event = { key, code: name, windowsVirtualKeyCode: keys[name], modifiers };
    await page.send("Input.dispatchKeyEvent", { ...event, type: text ? "keyDown" : "rawKeyDown", text });
    await page.send("Input.dispatchKeyEvent", { ...event, type: "keyUp" });
  };
  const type = (text) => page.send("Input.insertText", { text });
  const search = async (text) => {
    await run(`document.querySelector("input[type=search]").select()`);
    if (text) await type(text);
    else await run(`document.querySelector("input[type=search]").value = ""; document.querySelector("input[type=search]").dispatchEvent(new Event("input"))`);
  };
  const box = (title) => `document.querySelector('.pick[value="${id(title)}"]')`;
  const card = (title) => `${box(title)}.closest("article")`;
  const text = (selector) => run(`document.querySelector(${JSON.stringify(selector)})?.innerText.trim() ?? ""`);

  // A draft survives live search and Enter.
  await phone();
  await open("/library");
  const area = `${card("Tidal atlas")}.querySelector("textarea")`;
  await run(`${box("Tidal atlas")}.click(); ${box("Journal 1")}.click(); ${card("Tidal atlas")}.querySelector("summary").click(); ${area}.focus(); ${area}.value = "Unsaved words"`);
  await search("atlas");
  await until("the draft question", () => run(`!document.querySelector(".prompt").hidden`));
  await new Promise((done) => setTimeout(done, 400));
  assert.deepEqual(await run(`[${area}.value, document.querySelectorAll("article").length, document.querySelectorAll(".pick:checked").length]`), ["Unsaved words", 30, 2]);
  await press("Enter");
  assert.equal(await run("document.activeElement.textContent"), "Save and search");
  await run(`[...document.querySelectorAll(".prompt button")].find((b) => b.textContent === "Keep editing").click()`);
  assert.equal(await run(`document.activeElement === ${area} && ${area}.value`), "Unsaved words");
  passed("live search keeps an unsaved note");
  await run(`document.querySelector("nav a").click()`);
  await until("the browser's own warning", () => dialogs.length);
  assert.deepEqual([dialogs[0], await run(`${area}.value`)], ["beforeunload", "Unsaved words"]);
  passed("leaving the page warns about an unsaved note");
  await search("atlas");
  await until("the draft question", () => run(`!document.querySelector(".prompt").hidden`));
  await leave(() => run(`document.querySelector(".prompt button").click()`));
  assert.equal((await state("Tidal atlas")).note, "Unsaved words");
  assert.equal(await run("new URL(location.href).searchParams.get('q')"), "atlas");
  passed("save and search");

  // Selected items: matches stay selected, others are kept but out of reach.
  await open("/library");
  await run(`${box("Tidal atlas")}.click(); ${box("Journal 1")}.click()`);
  await search("atlas");
  await until("results", () => run(`document.querySelectorAll("article").length < 30`));
  assert.equal(await run(`${box("Tidal atlas")}.checked && document.querySelectorAll(".pick:checked").length`), 1);
  assert.match(await text("#status"), /1 selected item is hidden by this search\. Actions apply only/);
  assert.match(await text("#picked"), /1 selected, 1 hidden/);
  assert.deepEqual(await run(`new FormData(document.querySelector("#bulk")).getAll("id")`), [id("Tidal atlas")]);
  await search("");
  await until("the full list", () => run(`document.querySelectorAll("article").length === 30`));
  assert.equal(await run(`${box("Journal 1")}.checked && document.querySelectorAll(".pick:checked").length`), 2);
  passed("selection survives search without touching hidden items");
  await search("nothing-like-this");
  await until("no results", () => run(`!document.querySelector("article")`));
  assert.match(await text("#status"), /2 selected items are hidden/);
  assert.equal(await run(`document.querySelector("#bulk").checkVisibility()`), false);
  passed("no bulk actions while every selected item is hidden");

  // An empty tag is explained next to the field and keeps the selection.
  await open("/library");
  await run(`${box("Journal 1")}.click()`);
  await run(`document.querySelector(".more summary").click(); document.querySelector("[value=tag]").click()`);
  assert.deepEqual(await run(`[document.activeElement.id, document.activeElement.hasAttribute("aria-invalid"), document.querySelectorAll(".pick:checked").length]`), ["tag", true, 1]);
  assert.match(await text("#tag-problem"), /at least one tag/);
  passed("empty tag explained in place");

  // The selection bar by keyboard, at phone and desktop width.
  const occluded = () => run(`(() => {
    const e = document.activeElement, r = e.getBoundingClientRect(), bar = document.querySelector("#bulk");
    if (bar.contains(e)) return false;
    return r.bottom > bar.getBoundingClientRect().top || r.top < 0;
  })()`);
  for (const [width, height, bar] of [[390, 844, 64], [820, 1080, 64], [1440, 900, 64]]) {
    await page.send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });
    await open("/library");
    await run(`${box("Tidal atlas")}.focus()`);
    await press("Space");
    assert.ok(await run(`document.querySelector("#bulk").getBoundingClientRect().height`) <= bar, "the bar is one row");
    await press("Tab");
    assert.equal(await run("document.activeElement.textContent"), "Go to actions");
    await press("Enter");
    assert.equal(await run(`document.activeElement.getAttribute("id")`), "bulk");
    await press("Tab");
    assert.equal(await run(`document.querySelector("#bulk").contains(document.activeElement)`), true);
    if (width < 900) {
      await press("Enter");
      await press("Tab");
      assert.equal(await run("document.activeElement.id"), "tag");
      await press("Escape");
      assert.equal(await run(`document.activeElement.textContent + document.querySelector(".more").open`), "Morefalse");
    }
    // Focus moves through the bar without scrolling the list.
    await run(`${box("Journal 15")}.focus()`);
    await press("Space");
    const before = await run("scrollY");
    await press("Tab");
    await press("Enter");
    for (let k = 0; k < 4; k++) await press("Tab");
    assert.equal(await run("scrollY"), before);
    await run(`${box("Journal 15")}.click(); ${box("Tidal atlas")}.click(); ${box("Tidal atlas")}.click()`);
    await run(`document.querySelector("#bulk .jump").focus()`);
    await press("Enter");
    assert.equal(await run(`document.activeElement === ${box("Tidal atlas")} && scrollY`), 0);
    for (let k = 0; k < 45; k++) {
      await press("Tab");
      assert.equal(await occluded(), false, `Tab ${k} at ${width}: ${await run("document.activeElement.outerHTML.slice(0, 80)")}`);
    }
    for (let k = 0; k < 45; k++) {
      await press("Tab", 8);
      assert.equal(await occluded(), false, `Shift+Tab ${k} at ${width}`);
    }
    passed(`selection bar by keyboard at ${width} px`);
  }

  // Buttons never cover the title, and controls sit on the first line of the card.
  await phone();
  await open("/library");
  assert.equal(await run(`[...document.querySelectorAll("article")].some((a) => {
    const t = a.querySelector("h2").getBoundingClientRect();
    return [".actions", ".check"].some((s) => a.querySelector(s).getBoundingClientRect().bottom > t.top + 1 || a.querySelector(s).getBoundingClientRect().height < 44);
  }) || document.documentElement.scrollWidth > innerWidth`), false);
  passed("card layout on a phone");
  await run(`document.querySelector(".all-tags summary").click()`);
  assert.equal(await run(`document.querySelectorAll(".all-tags a").length`), 31);
  await press("Escape");
  assert.equal(await run(`document.querySelector(".all-tags").open`), false);
  passed("every tag in the menu");

  // Actions return to the same place and focus. Undo reverses exactly what changed.
  const focused = () => run(`(() => { const a = document.activeElement.closest("article"); return [a?.querySelector("h2").innerText ?? "", document.activeElement.className || document.activeElement.title || document.activeElement.innerText.trim()]; })()`);
  const top = (title) => run(`Math.round(${card(title)}.getBoundingClientRect().top)`);
  const near = (a, b, what) => assert.ok(Math.abs(a - b) <= 2, `${what}: ${a} and ${b}`);
  await run(`${card("Journal 10")}.scrollIntoView({ block: "center" })`);
  let at = await top("Journal 10");
  await leave(() => run(`${card("Journal 10")}.querySelector(".fav").click()`));
  near(await top("Journal 10"), at, "star");
  assert.deepEqual(await focused(), ["Journal 10", "fav"]);
  await run(`${card("Journal 10")}.querySelector("summary").click(); ${card("Journal 10")}.querySelector("textarea").value = "New note"`);
  at = await top("Journal 10");
  await leave(() => run(`${card("Journal 10")}.querySelector("[name=note] ~ .row button").click()`));
  near(await top("Journal 10"), at, "note");
  assert.match((await focused())[1], /^Edit note/);
  assert.equal(dialogs.length, 1, "saving a note must not warn");
  passed("stars and notes return to the same place");

  at = await top("Journal 10");
  await leave(() => run(`${card("Journal 10")}.querySelector(".move button").click()`));
  assert.deepEqual(await focused(), ["Journal 9", "Archive"]);
  near(await top("Journal 9"), at, "archive");
  await until("the message", () => text(".notice p"));
  assert.equal(await text(".notice p"), "1 item archived.");
  assert.equal(await run("location.search"), "");
  await leave(() => run(`document.querySelector(".notice button").click()`));
  assert.equal((await state("Journal 10")).status, "inbox");
  assert.deepEqual(await focused(), ["Journal 10", "Archive"]);
  passed("archive and Undo");

  await open("/library?tag=fifth");
  await api("POST", `/v1/items/${id("Journal 15")}/archive`, { archived: true }); // changed elsewhere meanwhile
  await run(`${box("Journal 25")}.click(); ${box("Journal 15")}.click(); ${box("Journal 5")}.click()`);
  await leave(() => run(`document.querySelector("#bulk > [value=archive]").click()`));
  await until("the message", () => text(".notice p"));
  assert.equal(await text(".notice p"), "2 items archived.");
  assert.deepEqual(await run(`[location.search, document.activeElement.className]`), ["?tag=fifth", "pick"]);
  await leave(() => run(`document.querySelector(".notice button").click()`));
  assert.deepEqual([(await state("Journal 25")).status, (await state("Journal 15")).status, (await state("Journal 5")).status], ["inbox", "archived", "inbox"]);
  await until("the message", () => text(".notice p"));
  assert.equal(await run("location.search"), "?tag=fifth");
  passed("bulk archive and Undo", await text(".notice p"));

  // The reader goes back to the same search, filter and tab.
  await open("/library?q=journal&tag=fifth&view=archived");
  await leave(() => run(`document.querySelector("h2 a").click()`));
  assert.equal(await run("location.pathname"), `/read/${id("Journal 15")}`);
  await leave(() => run(`document.querySelector(".fav").click()`));
  await leave(() => run(`document.querySelector(".tools a").click()`));
  assert.deepEqual(await run(`["q", "tag", "view"].map((k) => new URL(location.href).searchParams.get(k))`), ["journal", "fifth", "archived"]);
  assert.equal(await run("location.hash"), `#item-${id("Journal 15")}`);
  passed("reader returns to the same list");

  // A long note stays folded so the article is on screen, and is hidden while it is edited.
  await open(`/read/${id("Journal 29")}`);
  assert.ok(await run(`document.querySelector(".prose").getBoundingClientRect().top < innerHeight - 300`));
  await run(`document.querySelector(".note summary").click()`);
  assert.ok(await run(`document.querySelector(".note > p").getBoundingClientRect().height > innerHeight / 3`));
  await run(`document.querySelector(".annotate summary").click()`);
  assert.equal(await run(`document.querySelector(".note").checkVisibility()`), false);
  passed("long note folds in the reader");

  // The system setting is enough for dark mode, and every control shows its focus.
  const paper = () => run("getComputedStyle(document.body).backgroundColor");
  await page.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: "dark" }] });
  await open("/library");
  assert.equal(await paper(), "rgb(18, 26, 40)");
  assert.equal(await run(`getComputedStyle(document.querySelector(".fav")).backgroundColor`), "rgba(0, 0, 0, 0)");
  for (let k = 0; k < 25; k++) {
    await press("Tab");
    assert.ok(await run(`(() => { const a = document.activeElement; return [a, a.closest("label")].some((e) => e && getComputedStyle(e).outlineStyle !== "none"); })()`), await run("document.activeElement.outerHTML.slice(0, 80)"));
  }
  passed("dark buttons are quiet and focus is visible");

  // Without JavaScript the same forms, links and menus work.
  await page.send("Emulation.setScriptExecutionDisabled", { value: true });
  const click = async (selector) => {
    const { root } = await page.send("DOM.getDocument");
    const { nodeId } = await page.send("DOM.querySelector", { nodeId: root.nodeId, selector });
    await page.send("DOM.scrollIntoViewIfNeeded", { nodeId });
    const { model } = await page.send("DOM.getBoxModel", { nodeId });
    const [x, y] = [(model.content[0] + model.content[4]) / 2, (model.content[1] + model.content[5]) / 2];
    for (const kind of ["mousePressed", "mouseReleased"]) await page.send("Input.dispatchMouseEvent", { type: kind, x, y, button: "left", clickCount: 1 });
  };
  await page.send("Page.navigate", { url: `${base}/library` });
  await until("the plain page", () => run(`document.readyState === "complete" && location.pathname === "/library"`));
  assert.equal(await paper(), "rgb(18, 26, 40)");
  assert.equal(await run(`document.querySelector(".theme").checkVisibility()`), false);
  await click(".all-tags summary");
  assert.equal(await run(`document.querySelector(".all-tags .panel").checkVisibility()`), true);
  await click(".all-tags summary");
  await click(`#item-${id("Journal 28")} .pick`);
  assert.equal(await run(`document.querySelector("#bulk").checkVisibility()`), true);
  await click("#bulk > [value=archive]");
  await until("the message", () => text(".notice p"));
  assert.equal((await state("Journal 28")).status, "archived");
  await click(".notice button");
  await until("Undo", async () => (await state("Journal 28")).status === "inbox");
  await page.send("Emulation.setScriptExecutionDisabled", { value: false });
  passed("tags, selection and Undo without JavaScript");

  // The contents list of a long article.
  await page.send("Emulation.setEmulatedMedia", { features: [] });
  const desktop = (width) => page.send("Emulation.setDeviceMetricsOverride", { width, height: 900, deviceScaleFactor: 1, mobile: false });
  const part = (heading, count = 4) => `${heading}\n\n${`${filler.slice(0, 600)}\n\n`.repeat(count)}`;
  const sections = ["## Harbor", "### Staff", "#### Paint", "## Weather", "### Wind", ...Array.from({ length: 40 }, (_, k) => `## Year ${k + 1}`)];
  const tides = await api("POST", "/v1/items", { title: "Tide book", text: ["# Tide book", ...sections.map((s) => part(s)), "## Notes", "Short.", "## Thanks", "Short."].join("\n\n") });
  const short = await api("POST", "/v1/items", { title: "Short", text: "## a\n\n## b\n\n## c" });
  const read = `/read/${tides.id}`;
  const progress = async () => (await api("GET", "/v1/search?q=harbor")).items.find((i) => i.id === tides.id).progress;
  const mouse = (x, y, kind = "mouseMoved", more = {}) => page.send("Input.dispatchMouseEvent", { type: kind, x, y, ...more });
  const middle = (expression) => run(`(() => { const r = ${expression}.getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; })()`);
  const tap = async (expression) => {
    const at = await middle(expression);
    for (const kind of ["mousePressed", "mouseReleased"]) await mouse(...at, kind, { button: "left", clickCount: 1 });
  };
  const pause = (ms) => new Promise((done) => setTimeout(done, ms));
  const isOpen = () => run(`document.querySelector(".contents").open`);
  const link = (n) => `document.querySelector('.contents a[href="#section-${n}"]')`;
  const headingTop = (n) => run(`Math.round(document.querySelector("#section-${n}").getBoundingClientRect().top)`);
  const current = () => run(`[...document.querySelectorAll(".contents [aria-current]")].map((a) => a.innerText || a.textContent).join()`);
  const frame = () => run("new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))");
  const jumped = async (n) => {
    await until(`the jump to ${n}`, () => run(`location.hash === "#section-${n}" && document.activeElement.id === "section-${n}"`));
    await frame();
  };

  await open(`/read/${short.id}`);
  assert.equal(await run(`!!document.querySelector(".contents")`), false);
  passed("no contents list for a short article");

  for (const width of [1200, 1440]) {
    await desktop(width);
    await mouse(width / 2, 500);
    await open(read);
    const text = `JSON.stringify(document.querySelector(".prose").getBoundingClientRect())`;
    const before = await run(text);
    assert.equal(await isOpen(), false);
    assert.equal(await run(`document.querySelectorAll(".marks i").length`), 40);
    await mouse(...(await middle(`document.querySelector(".marks")`)));
    await until("the list on hover", isOpen);
    assert.equal(await run(text), before, "the article moved");
    assert.ok(await run(`(() => { const p = document.querySelector(".contents .panel").getBoundingClientRect(); return p.left >= 0 && p.top > 68 && p.bottom < innerHeight && p.right <= document.querySelector(".prose").getBoundingClientRect().left - 8; })()`), "the list covers something");
    // It stays while the pointer is on it and closes shortly after.
    await mouse(...(await middle(link(3))));
    await pause(500);
    assert.equal(await isOpen(), true);
    await mouse(width / 2, 500);
    await until("the list to close", async () => !(await isOpen()));
    // Passing over quickly or selecting text does not open it.
    await mouse(...(await middle(`document.querySelector(".marks")`)), "mouseMoved", { button: "left", buttons: 1 });
    await pause(200);
    assert.equal(await isOpen(), false);
    await mouse(width / 2, 500);
    passed(`contents by mouse at ${width} px`);
  }

  // Jump, current section, saved position and Back.
  await run("scrollTo(0, 700)");
  await frame();
  await mouse(...(await middle(`document.querySelector(".marks")`)));
  await until("the list on hover", isOpen);
  await run(`${link(30)}.scrollIntoView({ block: "center" })`);
  assert.equal(await run("scrollY"), 700, "the list scrolled the page");
  await tap(link(30));
  await jumped(30);
  assert.equal(await headingTop(30), 84);
  assert.equal(await current(), "Year 24");
  assert.equal(await isOpen(), true);
  assert.ok(await run(`(() => { const a = ${link(30)}.getBoundingClientRect(), p = document.querySelector(".panel").getBoundingClientRect(); return a.top >= p.top && a.bottom <= p.bottom; })()`));
  const ratio = await run("Math.round(scrollY / (document.documentElement.scrollHeight - innerHeight) * 10000)");
  await until("the saved position", async () => (await progress()) === ratio);
  passed("jump lands below the toolbar and saves the position", ratio);
  await run("history.back()");
  await until("the earlier place", () => run(`scrollY === 700 && location.hash === ""`));
  await frame();
  assert.equal(await current(), "Harbor");
  await run(`scrollTo(0, document.querySelector("#section-5").offsetTop - 50)`);
  await frame();
  assert.equal(await current(), "Weather");
  assert.equal(await run(`document.querySelectorAll(".marks .on").length`), 1);
  passed("Back returns to the earlier place and the current section follows");
  // The last sections cannot reach the toolbar. The selected one is still the current one.
  await until("the list", isOpen);
  await run(`${link(47)}.click()`);
  await jumped(47);
  assert.equal(await current(), "Notes");
  await run("scrollBy(0, -400)");
  await frame();
  assert.equal(await current(), "Year 40");
  await run(`${link(48)}.click()`);
  await jumped(48);
  assert.equal(await current(), "Thanks");
  passed("short last sections");

  // Text size keeps the place. The return address and resuming without a fragment still work.
  await mouse(720, 500);
  await run(`${link(20)}.click()`);
  await jumped(20);
  await run(`document.querySelector("#size").click()`);
  await frame();
  assert.ok(Math.abs((await headingTop(20)) - 84) < 900);
  await run(`document.querySelector("#size").click(); document.querySelector("#size").click()`);
  const now = () => run("Math.round(scrollY / (document.documentElement.scrollHeight - innerHeight) * 10000)");
  await until("the saved position", async () => (await progress()) === (await now()));
  const list = "/library?q=tide&tag=x";
  await open(`${read}?back=${encodeURIComponent(list)}`);
  const resumed = await now();
  near(resumed, await progress(), "resume");
  assert.ok(resumed > 1000);
  await run(`${link(10)}.click()`);
  await jumped(10);
  assert.equal(await run("new URL(location.href).searchParams.get('back')"), list);
  await leave(() => run(`document.querySelector(".fav").click()`));
  await until("the place after a form", async () => Math.abs((await headingTop(10)) - 84) < 12);
  assert.equal(await run("location.search + location.hash"), `?back=${encodeURIComponent(list)}`);
  await open(`${read}#section-12`);
  assert.equal(await headingTop(12), 84);
  passed("resume, return address, forms and text size");

  // Keyboard: focus opens the list, Escape closes it, and Enter jumps.
  await open(read);
  await run(`document.querySelector(".tools .bar > a").focus()`);
  await press("Tab");
  assert.deepEqual([await run("document.activeElement.innerText.trim()"), await isOpen()], ["Contents", true]);
  assert.equal(await run(`getComputedStyle(document.querySelector(".panel")).outlineStyle`), "solid");
  const still = await run("scrollY");
  for (let k = 0; k < 4; k++) await press("Tab");
  assert.equal(await run("document.activeElement.hash + scrollY"), `#section-5${still}`);
  await press("Escape");
  assert.deepEqual([await run("document.activeElement.tagName"), await isOpen()], ["SUMMARY", false]);
  await press("Tab");
  assert.deepEqual([await run("document.activeElement.id"), await isOpen()], ["size", false]);
  await press("Tab", 8);
  assert.equal(await isOpen(), true);
  for (let k = 0; k < 3; k++) await press("Tab");
  await press("Enter");
  await jumped(4);
  assert.deepEqual([await headingTop(4), await isOpen()], [84, false]);
  passed("contents by keyboard");

  // Touch: a button in the toolbar opens the same list, and selecting an entry closes it.
  await page.send("Emulation.setTouchEmulationEnabled", { enabled: true });
  const touchAt = async (x, y) => {
    await page.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] });
    await page.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
  };
  const touch = async (expression) => touchAt(...(await middle(expression)));
  for (const width of [320, 375, 390, 820]) {
    await page.send("Emulation.setDeviceMetricsOverride", { width, height: 844, deviceScaleFactor: 1, mobile: true });
    await open(read);
    assert.ok(await run(`(() => { const r = document.querySelector(".contents summary").getBoundingClientRect(); return r.width >= (innerWidth < 375 ? 38 : 44) && r.height >= 44 && r.top < 68; })()`));
    assert.equal(await run(`document.documentElement.scrollWidth > innerWidth || [...document.querySelectorAll(".tools .bar > *")].some((e, k, all) => k && e.getBoundingClientRect().left < all[k - 1].getBoundingClientRect().right)`), false, `toolbar at ${width}`);
    assert.ok(await run(`[document.querySelector(".tools .bar > a"), document.querySelector("#size")].every((e) => { const r = document.createRange(); r.selectNodeContents(e); return r.getBoundingClientRect().height < 34; })`), `wrapped toolbar text at ${width}`);
    await touch(`document.querySelector(".contents summary")`);
    await until("the list on touch", isOpen);
    assert.ok(await run(`(() => { const p = document.querySelector(".panel").getBoundingClientRect(); return p.left >= 0 && p.right <= innerWidth && p.bottom <= innerHeight; })()`));
    await touchAt(width / 2, 800); // elsewhere
    await until("the list to close", async () => !(await isOpen()));
    await touch(`document.querySelector(".contents summary")`);
    await until("the list on touch", isOpen);
    await run(`${link(8)}.scrollIntoView({ block: "center" })`);
    await touch(link(8));
    await jumped(8);
    assert.deepEqual([await isOpen(), await headingTop(8)], [false, 84]);
    passed(`contents by touch at ${width} px`);
  }
  await page.send("Emulation.setDeviceMetricsOverride", { width: 1366, height: 1024, deviceScaleFactor: 1, mobile: true });
  await open(read);
  assert.deepEqual(await run(`["svg", ".marks"].map((s) => document.querySelector(".contents " + s).checkVisibility())`), [true, false]);
  passed("a wide touch screen gets the button");
  await page.send("Emulation.setTouchEmulationEnabled", { enabled: false });

  // Without JavaScript: a disclosure below the title, in place and with working links.
  await desktop(1440);
  await page.send("Emulation.setScriptExecutionDisabled", { value: true });
  await page.send("Page.navigate", { url: `${base}${read}?plain` });
  await until("the plain reader", () => run(`document.readyState === "complete" && location.search === "?plain"`));
  assert.deepEqual(await run(`[document.querySelector(".reader .contents summary").innerText.trim(), ${link(4)}.checkVisibility()]`), ["Contents", false]);
  await click(".contents summary");
  assert.equal(await run(`${link(4)}.checkVisibility()`), true);
  await click('.contents a[href="#section-4"]');
  await until("the plain jump", async () => (await headingTop(4)) === 84);
  await page.send("Emulation.setScriptExecutionDisabled", { value: false });
  passed("contents without JavaScript");

  // Errors are pages with a way back.
  await open("/read/missing");
  assert.equal(await text("h1"), "Item unavailable");
  await leave(() => run(`document.querySelector("main a").click()`));
  assert.equal(await run("location.pathname"), "/library");
  passed("missing article page");
  console.log("All library checks passed.");
} finally {
  for (const step of cleanup.reverse()) await step();
}
