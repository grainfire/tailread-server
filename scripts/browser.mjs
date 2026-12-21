// Shared by the browser tests: a disposable hub, a throwaway headless Chrome and page helpers.
import { execFileSync, spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";

export const root = join(import.meta.dirname, "..");
export const tmp = mkdtempSync(join(tmpdir(), "tailread-e2e-"));
export const cleanup = [() => rmSync(tmp, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 })];
export const buildHub = (source = root) => execFileSync("go", ["build", "-o", join(tmp, "tailread"), "."], { cwd: source });

export async function until(what, check, ms = 15_000) {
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

export async function startHub(name, ...options) {
  const child = spawn(join(tmp, "tailread"), ["serve", "-port", "0", "-data", join(tmp, name), ...options], { stdio: ["ignore", "ignore", "pipe"] });
  cleanup.push(() => child.kill());
  for await (const line of createInterface({ input: child.stderr })) {
    const port = line.match(/127\.0\.0\.1:(\d+)/)?.[1];
    if (port) return { port: Number(port) };
  }
  throw new Error("hub did not start");
}

// Returns a function that sends one DevTools command. Its on(name, handler) receives events.
export async function startChrome() {
  const binary = process.env.CHROME ?? (process.platform === "darwin" ? "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" : "google-chrome-stable");
  const child = spawn(binary, [
    "--headless=new", "--remote-debugging-pipe", "--enable-unsafe-extension-debugging", "--no-first-run",
    "--no-default-browser-check", "--disable-background-networking",
    "--blink-settings=primaryHoverType=2,availableHoverTypes=2,primaryPointerType=4,availablePointerTypes=4", // a mouse
    "--use-mock-keychain", `--user-data-dir=${join(tmp, "profile")}`,
    "about:blank",
  ], { stdio: ["ignore", "ignore", "ignore", "pipe", "pipe"] });
  const exited = new Promise((resolve) => child.once("exit", resolve));
  cleanup.push(async () => (child.kill(), exited));
  const waiting = new Map();
  const handlers = new Map();
  let id = 0;
  let buffer = "";
  child.stdio[4].setEncoding("utf8").on("data", (chunk) => {
    const parts = (buffer + chunk).split("\0");
    buffer = parts.pop();
    for (const message of parts.map((part) => JSON.parse(part))) {
      if (message.method) handlers.get(message.method)?.(message.params, message.sessionId);
      const call = waiting.get(message.id);
      waiting.delete(message.id);
      if (message.error) call?.reject(new Error(`${call.method}: ${message.error.message}`));
      else call?.resolve(message.result);
    }
  });
  const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
    waiting.set(++id, { resolve, reject, method });
    child.stdio[3].write(JSON.stringify({ id, method, params, sessionId }) + "\0");
  });
  send.on = (name, handler) => handlers.set(name, handler);
  return send;
}

// Attaches to a tab or popup and runs expressions in it.
export async function attach(cdp, targetId) {
  const { sessionId } = await cdp("Target.attachToTarget", { targetId, flatten: true });
  const evaluate = async (expression) => {
    const { result, exceptionDetails } = await cdp("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true, userGesture: true }, sessionId);
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
    return result.value;
  };
  return { evaluate, targetId, sessionId, send: (method, params) => cdp(method, params, sessionId), close: () => cdp("Target.closeTarget", { targetId }) };
}

export const passed = (name, detail = "") => console.log(`PASS ${name}${detail && `: ${detail}`}`);
