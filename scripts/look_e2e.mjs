#!/usr/bin/env node
// Checks the text appearance panel of the reader in a throwaway Chrome profile against a disposable
// local hub. Usage: node scripts/look_e2e.mjs [folder for screenshots]   (set CHROME to use another Chrome binary)
import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { attach, buildHub, cleanup, passed, startChrome, startHub, until } from "./browser.mjs";

const shots = process.argv[2];

try {
  buildHub();
  const base = `http://127.0.0.1:${(await startHub("data")).port}`;
  const words = (n) => Array.from({ length: 150 }, (_, k) => `w${n}x${k}`).join(" ");
  const sections = Array.from({ length: 24 }, (_, n) => `## Part ${n + 1}\n\n${words(n)} [a link](https://example.com/) and \`code ${n}\`.\n\n${"Made-up words for a long page. ".repeat(25)}`);
  const response = await fetch(`${base}/v1/items`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ title: "Harbor lights", note: "A note", text: `# Harbor lights\n\n${sections.join("\n\n")}\n\n\`\`\`\nblock\n\`\`\`\n\n| a | b |\n| --- | --- |\n| 1 | 2 |\n` }),
  });
  const { id } = await response.json();
  const read = `/read/${id}`;
  const progress = async () => (await (await fetch(`${base}/v1/search`)).json()).items[0].progress;

  const cdp = await startChrome();
  const { targetId } = await cdp("Target.createTarget", { url: "about:blank" });
  const page = await attach(cdp, targetId);
  const run = page.evaluate;
  await page.send("Page.enable");
  await page.send("Runtime.enable");
  await page.send("Log.enable");
  await page.send("Network.enable");
  const problems = [];
  cdp.on("Log.entryAdded", ({ entry }) => entry.level === "error" && problems.push(entry.text));
  cdp.on("Runtime.exceptionThrown", ({ exceptionDetails }) => problems.push(exceptionDetails.text));
  cdp.on("Network.requestWillBeSent", ({ request }) => /^(http|https):/.test(request.url) && !request.url.startsWith(base) && problems.push(`outside request: ${request.url}`));

  const screen = (width, height, mobile = false) => page.send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile });
  const system = (value) => page.send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value }] });
  const frame = () => run("new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))");
  const open = async (path = read) => {
    await run("window.stale = true");
    await page.send("Page.navigate", { url: base + path });
    await until(path, () => run(`document.readyState === "complete" && !window.stale`));
    await frame();
  };
  // Scrolls only the panel: scrollIntoView would also move the page behind the sticky toolbar.
  const click = async (selector) => {
    const [x, y] = await run(`(() => { const e = document.querySelector(${JSON.stringify(selector)}); const p = e.closest('#look-panel'); if (p) p.scrollTop += e.getBoundingClientRect().bottom - p.getBoundingClientRect().bottom + 14; const r = e.getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2]; })()`);
    for (const type of ["mousePressed", "mouseReleased"]) await page.send("Input.dispatchMouseEvent", { type, x, y, button: "left", clickCount: 1 });
    await frame();
  };
  const press = async (key, code, modifiers = 0) => {
    const text = { Enter: "\r", " ": " " }[key];
    const event = { key, code: key === " " ? "Space" : key, windowsVirtualKeyCode: code, modifiers };
    await page.send("Input.dispatchKeyEvent", { ...event, type: text ? "keyDown" : "rawKeyDown", text });
    await page.send("Input.dispatchKeyEvent", { ...event, type: "keyUp" });
    await frame();
  };
  const isOpen = () => run(`!document.querySelector("#look-panel").hidden && document.querySelector("#look").getAttribute("aria-expanded") === "true"`);
  const style = (selector, name) => run(`getComputedStyle(document.querySelector(${JSON.stringify(selector)})).${name}`);
  const size = () => style(".prose", "fontSize");
  const smaller = "[data-step='-1']";
  const larger = "[data-step='1']";
  const option = (value) => `#look-panel [value=${value}]`;
  const shown = () => run(`document.querySelector("#look-panel output").textContent`);
  const stored = () => run(`["size", "font", "color"].map((name) => localStorage.getItem(name))`);
  const pick = (color) => run(`(() => { const e = document.querySelector("#look-panel [type=color]"); e.value = "${color}"; e.dispatchEvent(new Event("input", { bubbles: true })); })()`);
  const status = () => run(`document.querySelector("#look-status").textContent`);
  const shoot = async (name) => shots && writeFileSync(join(shots, `${name}.png`), Buffer.from((await page.send("Page.captureScreenshot")).data, "base64"));

  // Size: the control opens a panel and changes nothing by itself.
  await screen(1000, 900);
  await system("light");
  await open();
  assert.deepEqual([await isOpen(), await size()], [false, "21px"]);
  await click("#look");
  assert.deepEqual([await isOpen(), await size(), await shown()], [true, "21px", "21 px"]);
  await click(larger);
  assert.deepEqual([await size(), await shown()], ["23px", "23 px"]);
  for (let k = 0; k < 9; k++) await click(larger);
  assert.deepEqual([await size(), await run(`document.querySelector("${larger}").ariaDisabled`)], ["37px", "true"]);
  assert.equal(await run("document.documentElement.scrollWidth <= innerWidth"), true);
  for (let k = 0; k < 12; k++) await click(smaller);
  assert.deepEqual([await size(), await shown(), await run(`document.querySelector("${smaller}").ariaDisabled`)], ["16px", "16 px", "true"]);
  await open();
  assert.equal(await size(), "16px");
  passed("size applies, stops at both ends and persists");

  // Sizes saved by older versions. An unknown value counts as no choice.
  for (const [value, wide, narrow] of [["small", "18px", "15.5px"], ["normal", "21px", "17px"], ["large", "25px", "20px"], ["undefined", "21px", "17px"]]) {
    await run(`localStorage.setItem("size", "${value}")`);
    for (const [width, want] of [[1000, wide], [390, narrow]]) {
      await screen(width, 900);
      await open();
      assert.equal(await size(), want, `${value} at ${width}`);
      assert.equal((await stored())[0], value);
    }
  }
  await screen(1000, 900);
  passed("sizes saved by older versions");

  // Fonts: article text and headings change. Code does not. Each name shows its own face.
  await run("localStorage.clear()");
  await open();
  await click("#look");
  const faces = new Set();
  const widths = new Set();
  for (const value of ["serif", "sans", "mono", "readable"]) {
    await click(option(value));
    const face = await style(".prose", "fontFamily");
    faces.add(face);
    widths.add(await run(`(() => { const r = document.createRange(); r.selectNodeContents(document.querySelector(".prose h2")); return r.getBoundingClientRect().width; })()`));
    for (const part of [".reader > h1", ".prose h2", `#look-panel .${value}`]) assert.equal(await style(part, "fontFamily"), face, part);
    assert.match(await style(".prose code", "fontFamily"), /^monospace$/);
    await open();
    assert.equal(await style(".prose", "fontFamily"), face, "after reloading");
    await click("#look");
    assert.equal(await run(`document.querySelector("${option(value)}").checked`), true);
  }
  assert.deepEqual([faces.size, widths.size], [4, 4]);
  passed("fonts apply, differ and persist");

  // Colors, in light, sepia and dark themes and on both backgrounds behind text.
  const channels = (text) => (text.startsWith("#") ? [1, 3, 5].map((at) => parseInt(text.slice(at, at + 2), 16)) : text.match(/\d+/g).slice(0, 3).map(Number));
  const luminance = (color) => channels(color).map((c) => (c / 255 <= 0.04045 ? c / 255 / 12.92 : ((c / 255 + 0.055) / 1.055) ** 2.4)).reduce((sum, c, k) => sum + c * [0.2126, 0.7152, 0.0722][k], 0);
  const contrast = (a, b) => (Math.max(luminance(a), luminance(b)) + 0.05) / (Math.min(luminance(a), luminance(b)) + 0.05);
  let lowest = Infinity;
  await run("localStorage.clear()");
  for (const theme of ["light", "sepia", "dark"]) {
    if (theme === "sepia") await run(`localStorage.setItem("theme", "sepia")`);
    else {
      await run(`localStorage.removeItem("theme")`);
      await system(theme);
    }
    await open();
    const plain = { link: await style(".prose a", "color"), code: await style(".prose code", "color"), pre: await style(".prose pre", "color"), note: await style(".note", "color"), button: await style("#look", "color") };
    await click("#look");
    const seen = new Set();
    for (const value of ["default", "strong", "soft", "brown", "green", "plum"]) {
      await click(option(value));
      const color = await style(".prose p", "color");
      seen.add(color);
      assert.notEqual(color, plain.link);
      for (const back of [await style("body", "backgroundColor"), await style(".prose table", "backgroundColor")]) {
        lowest = Math.min(lowest, contrast(color, back));
        assert.ok(contrast(color, back) >= 4.5, `${value} in ${theme}: ${contrast(color, back)}`);
      }
      if (value !== "default") assert.equal(await style(".reader > h1", "color"), color);
      await run(`document.querySelector("#look").blur()`);
      assert.deepEqual({ link: await style(".prose a", "color"), code: await style(".prose code", "color"), pre: await style(".prose pre", "color"), note: await style(".note", "color") }, { link: plain.link, code: plain.code, pre: plain.pre, note: plain.note });
      assert.match(await style(".prose a", "textDecorationLine"), /underline/);
      await open();
      assert.equal(await style(".prose p", "color"), color, "after reloading");
      await click("#look");
    }
    assert.equal(seen.size, 6);
    await click(option("default"));
  }
  await run(`localStorage.removeItem("theme")`);
  passed("color presets in light, sepia and dark", `lowest contrast ${lowest.toFixed(2)}`);

  // A custom color is kept as chosen. The panel says when it is hard to read, in each theme.
  await system("light");
  await open();
  await click("#look");
  const before = await style(".prose p", "color");
  await click(option("custom"));
  assert.deepEqual([await style(".prose p", "color"), await status()], [before, ""]);
  await pick("#ffee99");
  assert.equal(await style(".prose p", "color"), "rgb(255, 238, 153)");
  assert.match(await status(), /Hard to read.*darker/);
  assert.equal((await stored())[2], "#ffee99");
  await system("dark");
  await until("the warning to go", async () => (await status()) === "");
  await pick("#222222");
  assert.match(await status(), /Hard to read.*lighter/);
  await open();
  assert.equal(await style(".prose p", "color"), "rgb(34, 34, 34)");
  await click("#look");
  assert.match(await status(), /Hard to read/);
  passed("custom color and its warning");

  // Reset. The theme is not a text setting.
  await run(`localStorage.setItem("theme", "light")`);
  await click(larger);
  await click(option("mono"));
  await click("#look-panel .reset");
  assert.deepEqual([await stored(), await size(), await shown(), await status()], [[null, null, null], "21px", "21 px", "Defaults restored."]);
  assert.deepEqual(await run(`[...document.querySelectorAll("#look-panel :checked")].map((e) => e.value)`), ["dark", "serif", "default"]);
  assert.equal(await run(`document.querySelector("#look-panel [type=color]").checkVisibility()`), false);
  await open();
  assert.deepEqual([await size(), await run("document.documentElement.dataset.theme")], ["21px", "light"]);
  passed("reset");

  // Choices are on the root element before the body exists, so the first paint has them.
  await run(`localStorage.setItem("size", "huge"); localStorage.setItem("font", "sans"); localStorage.setItem("color", "#123456")`);
  const { identifier } = await page.send("Page.addScriptToEvaluateOnNewDocument", {
    source: `new MutationObserver((_, watch) => { if (!document.body) return; watch.disconnect(); const { size, font, color } = document.documentElement.dataset; window.early = [size, font, color, document.documentElement.style.getPropertyValue("--custom")]; }).observe(document, { childList: true, subtree: true });`,
  });
  await open();
  await page.send("Page.removeScriptToEvaluateOnNewDocument", { identifier });
  assert.deepEqual(await run("window.early"), ["huge", "sans", "custom", "#123456"]);
  passed("choices apply before the first paint");

  // The passage below the toolbar stays there, the contents list follows and the hub gets the place.
  const now = () => run("Math.round((scrollY / (document.documentElement.scrollHeight - innerHeight)) * 10000)");
  // Finds the first word below the toolbar, then where a word is.
  const first = () => run(`(() => {
    for (const p of document.querySelectorAll(".prose p")) {
      if (p.getBoundingClientRect().bottom < 90) continue;
      const node = p.firstChild; const r = document.createRange();
      for (const m of node.data.matchAll(/w\\d+x\\d+/g)) { r.setStart(node, m.index); r.setEnd(node, m.index + m[0].length); if (r.getBoundingClientRect().bottom > 78) return m[0]; }
    }
  })()`);
  const top = (word) => run(`(() => {
    for (const p of document.querySelectorAll(".prose p")) {
      const at = p.firstChild.data.search(/\\b${word}\\b/); if (at < 0) continue;
      const r = document.createRange(); r.setStart(p.firstChild, at); r.setEnd(p.firstChild, at + 1); return r.getBoundingClientRect().top;
    }
  })()`);
  const section = () => run(`document.querySelector(".contents [aria-current]")?.textContent`);
  const expected = () => run(`[...document.querySelectorAll(".prose h3")].findLast((h) => h.getBoundingClientRect().top <= 100)?.textContent`);
  for (const [width, height] of [[1000, 900], [390, 844], [1440, 900]]) {
    await run("localStorage.clear()");
    await screen(width, height);
    await open();
    await run(`(() => { const p = document.querySelectorAll(".prose h3")[11].nextElementSibling; scrollBy(0, p.getBoundingClientRect().top + p.offsetHeight / 2 - 80); })()`);
    await frame();
    const word = await first();
    const start = [await top(word), await run("scrollY")];
    assert.match(word, /^w11x/);
    await click("#look");
    for (const change of [larger, larger, larger, option("mono"), option("readable"), larger, option("sans"), smaller, option("brown"), smaller]) {
      await click(change);
      await frame();
      assert.ok(Math.abs((await top(word)) - start[0]) <= 6, `${change} at ${width}: ${word} moved from ${start[0]} to ${await top(word)}`);
      assert.deepEqual([await section(), await expected()], ["Part 12", "Part 12"]);
    }
    await until("the hub to have the place", async () => Math.abs((await progress()) - (await now())) <= 1);
    await open();
    assert.ok(Math.abs((await top(word)) - start[0]) <= 8, `reopened at ${width}: ${await top(word)}`);
    // Leaving at once must save the place too.
    await click("#look");
    await click(larger);
    await click(larger);
    const at = await now();
    await open();
    assert.ok(Math.abs((await now()) - at) <= 1, "left at once");
    // Back to the first look, back to the first place.
    await click("#look");
    await click("#look-panel .reset");
    assert.ok(Math.abs((await run("scrollY")) - start[1]) <= 45, `after reset: ${await run("scrollY")}, was ${start[1]}`);
  }
  // A heading that the contents list jumped to stays selected. The top of the page stays the top.
  await screen(1000, 900);
  await open("/library"); // from the article itself this would only be a jump
  await open(`${read}#section-7`);
  await click("#look");
  for (const change of [larger, option("mono"), smaller, smaller, smaller]) {
    await click(change);
    assert.ok(Math.abs((await run(`document.querySelector("#section-7").getBoundingClientRect().top`)) - 84) <= 1);
    assert.equal(await section(), await expected());
  }
  await run("scrollTo(0, 0)");
  await frame();
  await click(larger);
  assert.equal(await run("scrollY"), 0);
  passed("the passage, the contents list and the saved position");

  // Keyboard.
  await system("light");
  await run("localStorage.clear()");
  await open();
  await run(`scrollTo(0, 5000); document.querySelector("#look").focus({ preventScroll: true })`);
  await frame();
  await press("Enter", 13);
  assert.equal(await isOpen(), true);
  const focus = () => run(`document.activeElement.value || document.activeElement.ariaLabel || document.activeElement.textContent`);
  await press("Tab", 9);
  assert.deepEqual([await focus(), await run("scrollY")], ["Smaller text", 5000]);
  await press("Tab", 9);
  await press(" ", 32);
  assert.deepEqual([await focus(), await size()], ["Larger text", "23px"]);
  await press("Tab", 9);
  assert.equal(await focus(), "light");
  await press("ArrowRight", 39);
  assert.deepEqual([await focus(), await run("document.documentElement.dataset.theme")], ["sepia", "sepia"]);
  await press("ArrowLeft", 37);
  assert.deepEqual([await focus(), await run("document.documentElement.dataset.theme")], ["light", "light"]);
  await press("Tab", 9);
  assert.equal(await focus(), "serif");
  assert.equal(await run(`getComputedStyle(document.activeElement.parentElement).outlineStyle`), "solid");
  await press("ArrowDown", 40);
  assert.deepEqual([await focus(), (await stored())[1]], ["sans", "sans"]);
  await press("Tab", 9);
  await press("ArrowUp", 38);
  assert.deepEqual([await focus(), (await stored())[2]], ["custom", "#202d41"]);
  await press("Tab", 9);
  assert.equal(await run("document.activeElement.type"), "color");
  await press("Tab", 9);
  assert.equal(await focus(), "Reset");
  const still = await run("scrollY");
  await press("Tab", 9, 8);
  await press("Tab", 9);
  await press("Escape", 27);
  assert.equal(await run("scrollY"), still);
  assert.deepEqual([await isOpen(), await run("document.activeElement.id")], [false, "look"]);
  await press("Enter", 13);
  await press("Tab", 9, 8);
  assert.equal(await isOpen(), false, "leaving the panel");
  await click("#look");
  await click(".prose p");
  assert.equal(await isOpen(), false, "a click elsewhere");
  passed("keyboard and closing");

  // Names for screen readers.
  await click("#look");
  const { nodes } = await page.send("Accessibility.getFullAXTree");
  const names = nodes.filter((node) => !node.ignored).map((node) => `${node.role?.value}: ${node.name?.value}`);
  for (const name of ["button: Text appearance", "group: Text appearance", "group: Size", "button: Smaller text", "button: Larger text", "group: Paper", "radio: Light", "radio: Sepia", "radio: Dark", "group: Font", "radio: Serif", "radio: Sans", "radio: Monospace", "radio: Easy to read", "group: Text color", "radio: Default", "radio: Custom", "button: Reset"]) assert.ok(names.includes(name), `${name} is missing`);
  assert.ok(names.some((name) => /: Custom text color/.test(name)));
  passed("screen reader names");

  // Phones, including a short one on its side.
  for (const [width, height] of [[320, 640], [390, 844], [844, 390]]) {
    await screen(width, height, true);
    await open();
    await click("#look");
    await click(option("custom")); // shows the color picker
    assert.equal(await run(`(() => { const p = document.querySelector("#look-panel").getBoundingClientRect(); return p.left >= 0 && p.right <= innerWidth && p.top >= 68 && p.bottom <= innerHeight && document.documentElement.scrollWidth <= innerWidth; })()`), true, `panel at ${width}`);
    assert.deepEqual(await run(`[...document.querySelectorAll("#look-panel :is(label, button, [type=color])")].filter((e) => e.offsetHeight < 44 || e.offsetWidth < 44 || e.scrollWidth > e.clientWidth + 1).map((e) => e.outerHTML)`), [], `targets at ${width}`);
    await click("#look-panel .reset");
    assert.equal(await status(), "Defaults restored.");
  }
  passed("phone widths");

  if (shots) {
    for (const [name, theme, width, height] of [["desktop-light", "light", 1280, 860], ["desktop-dark", "dark", 1280, 860], ["phone", "light", 390, 844], ["phone-dark-warning", "dark", 390, 844]]) {
      await screen(width, height);
      await run(`localStorage.clear(); localStorage.setItem("theme", "${theme}")`);
      await open("/library");
      await open(`${read}#section-3`);
      await click("#look");
      if (name === "desktop-dark") await click(option("brown"));
      if (name.endsWith("warning")) {
        await click(option("custom"));
        await pick("#3a4a66");
        await click(option("readable"));
      }
      await shoot(name);
    }
  }
  assert.deepEqual(problems, []);
  passed("no errors, blocked styles or outside requests");
  console.log("All text appearance checks passed.");
} finally {
  for (const step of cleanup.reverse()) await step();
}
