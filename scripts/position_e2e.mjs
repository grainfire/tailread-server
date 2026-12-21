#!/usr/bin/env node
// Checks that a reopened article shows the latest place, in a throwaway Chrome profile against a
// disposable local hub. Requests are held and released to fix their order, so nothing depends on
// timing. Usage: node scripts/position_e2e.mjs [rounds] [check]   (set CHROME to use another Chrome binary)
import assert from "node:assert/strict";
import { attach, buildHub, cleanup, passed, startChrome, startHub, until } from "./browser.mjs";

const rounds = Number(process.argv[2] ?? 1);
const only = process.argv[3] ?? "";

try {
  buildHub();
  const base = `http://127.0.0.1:${(await startHub("data")).port}`;
  const cdp = await startChrome();
  // Every request pauses here. rule() returns "fail" to break it or a promise to hold it.
  let rule = () => undefined;
  cdp.on("Fetch.requestPaused", async ({ requestId, request, responseStatusCode }, sessionId) => {
    const stage = responseStatusCode ? "answered" : "sent";
    const verdict = await rule(request, stage);
    const [method, params] = verdict === "fail" ? ["Fetch.failRequest", { errorReason: "ConnectionFailed" }] : ["Fetch.continueRequest", {}];
    await cdp(method, { requestId, ...params }, sessionId).catch(() => {}); // its page may be gone
  });

  // A new tab in its own browser context, so storage, popups and kept pages of one check cannot
  // reach the next one.
  let page, context;
  const run = (expression) => page.evaluate(expression);
  const fresh = async () => {
    if (context) await cdp("Target.disposeBrowserContext", { browserContextId: context });
    ({ browserContextId: context } = await cdp("Target.createBrowserContext"));
    const { targetId } = await cdp("Target.createTarget", { url: "about:blank", browserContextId: context });
    page = await attach(cdp, targetId);
    await page.send("Page.enable");
    await page.send("Network.enable");
    await page.send("Emulation.setDeviceMetricsOverride", { width: 1000, height: 900, deviceScaleFactor: 1, mobile: false });
    await page.send("Fetch.enable", { patterns: ["Request", "Response"].map((requestStage) => ({ urlPattern: "*/read/*", requestStage })) });
  };
  const gate = () => {
    const it = {};
    it.wait = new Promise((resolve) => (it.open = resolve));
    return it;
  };

  let path, id;
  const filler = "Made-up words for a long page. ".repeat(20);
  const article = async () => {
    const response = await fetch(`${base}/v1/items`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ title: "Long walk", text: `# Long walk\n\n${`${filler}\n\n`.repeat(40)}## Second half\n\n${`${filler}\n\n`.repeat(40)}` }),
    });
    ({ id } = await response.json());
    path = `/read/${id}`;
  };
  // What the hub has. Another device writes with the same request.
  const stored = async () => (await (await fetch(`${base}/v1/search`)).json()).items.find((i) => i.id === id).progress;
  const elsewhere = async (value) => assert.equal((await fetch(`${base}${path}/position`, { method: "POST", body: String(value) })).status, 204);
  const ready = async () => {
    await until("the page", () => run(`document.readyState === "complete" && !window.stale`));
    await run("new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)))");
  };
  const go = async (to) => {
    await run("window.stale = true");
    page.send("Page.navigate", { url: base + to }).catch(() => {}); // answers once the page arrives
  };
  const open = async (to = path) => (await go(to), ready());
  const place = () => run("Math.round((scrollY / (document.documentElement.scrollHeight - innerHeight)) * 10000)");
  const scroll = (value) => run(`new Promise((done) => {
    addEventListener("scroll", () => requestAnimationFrame(done), { once: true });
    scrollTo(0, (document.documentElement.scrollHeight - innerHeight) * ${value / 10000});
  })`);
  const near = async (value, what) => assert.ok(Math.abs((await place()) - value) <= 5, `${what}: at ${await place()}, expected ${value}`);
  const saved = (value) => until(`the hub to have ${value}`, async () => Math.abs((await stored()) - value) <= 5);
  const isSave = (request) => request.method === "POST";
  // The page has the answers to this many of its saves. Seen from outside, because Chrome runs
  // nothing in a page that is about to be replaced.
  const saves = new Set();
  let answers = 0;
  cdp.on("Network.requestWillBeSent", ({ requestId, request }, sessionId) => sessionId === page.sessionId && isSave(request) && saves.add(requestId));
  cdp.on("Network.loadingFinished", ({ requestId }) => saves.delete(requestId) && answers++);
  const acknowledged = (count = 1) => until("the answers", () => answers >= count);

  const checks = {
    // The page is requested, the save after a pause finishes, and only then does the page arrive.
    async "a save that finishes while the page reloads"() {
      await elsewhere(1000);
      await open();
      await near(1000, "resume");
      const response = gate();
      const requested = gate();
      rule = (request, stage) => {
        if (isSave(request) || stage === "sent") return;
        requested.open();
        return response.wait;
      };
      await scroll(5000);
      await go(path);
      await requested.wait;
      await saved(5000);
      await acknowledged();
      response.open();
      await ready();
      await near(5000, "after reloading");
    },
    async "a reload before the pause"() {
      await elsewhere(1000);
      await open();
      await scroll(5000);
      await open();
      await near(5000, "after reloading");
      await saved(5000);
    },
    async "another device after a save on leaving"() {
      await open();
      await scroll(5000);
      await open("/library");
      await saved(5000);
      await elsewhere(8000);
      await open();
      await near(8000, "reopened");
      assert.equal(await stored(), 8000);
    },
    async "another device after a save on a pause"() {
      await open();
      await scroll(5000);
      await saved(5000);
      await acknowledged();
      await open("/library");
      await elsewhere(0);
      await open();
      await near(0, "reopened");
      assert.equal(await stored(), 0);
    },
    async "failed saves are retried"() {
      await elsewhere(1000);
      await open();
      rule = (request) => (isSave(request) ? "fail" : undefined);
      await scroll(5000);
      await open("/library");
      assert.equal(await stored(), 1000);
      rule = () => undefined;
      await open();
      await near(5000, "reopened");
      await saved(5000);
    },
    async "another device after a failed save"() {
      await elsewhere(1000);
      await open();
      rule = (request) => (isSave(request) ? "fail" : undefined);
      await scroll(5000);
      await open("/library");
      rule = () => undefined;
      await elsewhere(8000);
      await open();
      await near(8000, "reopened");
      assert.equal(await stored(), 8000);
    },
    // The first save reaches the hub after the second.
    async "saves arriving out of order"() {
      await open();
      const first = gate();
      const arrived = gate();
      let saves = 0;
      rule = (request, stage) => {
        if (!isSave(request) || stage !== "sent" || saves++) return;
        arrived.open();
        return first.wait;
      };
      await scroll(3000);
      await arrived.wait;
      await scroll(6000);
      await saved(6000);
      await acknowledged();
      first.open();
      await saved(3000);
      await acknowledged(2);
      rule = () => undefined;
      await open();
      await near(6000, "reopened");
      await saved(6000);
    },
    // Without the back/forward cache, Back shows the page as it was first downloaded.
    async "Back to a downloaded copy"() {
      await elsewhere(1000);
      await open();
      await scroll(5000);
      await saved(5000);
      await acknowledged();
      await run(`window.open("about:blank", "", "popup"); 0`); // keeps the page out of that cache
      await open("/library");
      await run("window.stale = true; history.back()");
      await ready();
      assert.equal(await run(`document.querySelector(".reader").dataset.position`), "1000", "not the downloaded copy");
      await near(5000, "after Back");
    },
    async "Back through the back/forward cache"() {
      await elsewhere(1000);
      await open();
      await scroll(5000);
      await run("window.kept = true");
      await open("/library");
      await saved(5000);
      await run("history.back()");
      await until("the kept page", () => run("window.kept === true"));
      await near(5000, "after Back");
      await scroll(7000);
      await open("/library");
      await open();
      await near(7000, "reopened");
      await saved(7000);
    },
    async "a value left by an old version"() {
      await elsewhere(8000);
      await run(`localStorage.setItem("pending:${path}", "5000")`);
      await open();
      await near(8000, "opened");
      assert.equal(await stored(), 8000);
    },
    async "a fragment wins over the saved place"() {
      await elsewhere(1000);
      await open();
      await scroll(9000);
      await open("/library");
      await open(`${path}#section-2`);
      assert.equal(await run(`Math.round(document.querySelector("#section-2").getBoundingClientRect().top)`), 84);
    },
  };
  const failures = [];
  for (const [name, check] of Object.entries(checks)) {
    if (!name.includes(only)) continue;
    let good = 0;
    for (let k = 0; k < rounds; k++) {
      rule = () => undefined;
      await fresh();
      saves.clear();
      await open("/library");
      await article();
      answers = 0;
      try {
        await check();
        good++;
      } catch (error) {
        failures.push(error);
        if (!process.env.KEEP_GOING) throw error;
        console.log("    ", error.message);
      }
    }
    if (good === rounds) passed(name, rounds > 1 ? `${good} of ${rounds}` : "");
    else console.log(`FAIL ${name}: ${good} of ${rounds} good`);
  }
  assert.equal(failures.length, 0);
  console.log("All position checks passed.");
} finally {
  for (const step of cleanup.reverse()) await step();
}
