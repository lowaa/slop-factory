// Browser test harness backend selection.
//
// Prefer a Chrome DevTools Protocol endpoint (CHROMIUM_CDP_URL, or local
// http://127.0.0.1:9222 if set up), and fall back to Playwright's own
// Chromium when no CDP endpoint answers. Set BROWSER_BACKEND=cdp or
// playwright to force one.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { chromium } from "playwright";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");

const VIEWPORTS = Object.freeze({
  desktop: Object.freeze({ width: 1440, height: 900 }),
  mobile: Object.freeze({
    width: 390,
    height: 844,
    isMobile: true,
    hasTouch: true,
    deviceScaleFactor: 3,
  }),
});

// Keep local secrets out of the checkout, but let a repo-root .env provide
// CHROMIUM_CDP_URL / CHROMIUM_CDP_TOKEN during development.
function loadDotEnv() {
  let text;
  try {
    text = fs.readFileSync(path.join(ROOT, ".env"), "utf8");
  } catch {
    return;
  }
  for (const line of text.split(/\r?\n/)) {
    if (!line.trim() || line.trim().startsWith("#")) continue;
    const match = /^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*)\s*$/.exec(line);
    if (!match) continue;
    let value = match[2].trim();
    if (
      (value.startsWith('"') && value.endsWith('"')) ||
      (value.startsWith("'") && value.endsWith("'"))
    ) {
      value = value.slice(1, -1);
    }
    if (process.env[match[1]] === undefined) process.env[match[1]] = value;
  }
}

export function contextOptionsFor(nameOrSize) {
  if (nameOrSize === "mobile") {
    return {
      viewport: { width: VIEWPORTS.mobile.width, height: VIEWPORTS.mobile.height },
      isMobile: VIEWPORTS.mobile.isMobile,
      hasTouch: VIEWPORTS.mobile.hasTouch,
      deviceScaleFactor: VIEWPORTS.mobile.deviceScaleFactor,
    };
  }
  if (nameOrSize === "desktop") {
    return { viewport: { ...VIEWPORTS.desktop } };
  }
  const match = /^(\d+)x(\d+)$/.exec(nameOrSize);
  if (!match) {
    throw new Error(
      `unknown viewport ${nameOrSize}; use desktop, mobile or WIDTHxHEIGHT`,
    );
  }
  return { viewport: { width: Number(match[1]), height: Number(match[2]) } };
}

async function connectCdp() {
  const endpoint = (process.env.CHROMIUM_CDP_URL || "http://127.0.0.1:9222").replace(
    /\/+$/,
    "",
  );
  const token = process.env.CHROMIUM_CDP_TOKEN || "";
  const headers = token ? { Authorization: `Bearer ${token}` } : {};
  let wsUrl = endpoint;
  let version = "";
  if (!/^wss?:\/\//.test(endpoint)) {
    const response = await fetch(`${endpoint}/json/version`, {
      headers,
      signal: AbortSignal.timeout(2500),
    });
    if (!response.ok) {
      throw new Error(`GET /json/version returned HTTP ${response.status}`);
    }
    const info = await response.json();
    wsUrl = info.webSocketDebuggerUrl;
    version = info.Browser || "";
    if (!wsUrl) throw new Error("CDP /json/version returned no webSocketDebuggerUrl");
  }
  const browser = await chromium.connectOverCDP(wsUrl, {
    headers,
    timeout: 10000,
  });
  return {
    browser,
    backend: "cdp",
    detail: version || browser.version(),
    endpoint,
  };
}

async function launchPlaywright() {
  const args = [
    "--disable-dev-shm-usage",
    "--enable-gpu",
    "--use-angle=gl",
    "--ignore-gpu-blocklist",
  ];
  // channel "chromium" is the full Chromium in new-headless mode, which keeps
  // the host GPU via ANGLE/GL; the headless shell falls back to SwiftShader.
  // Neither opens a visible window or steals focus.
  try {
    const browser = await chromium.launch({ headless: true, channel: "chromium", args });
    return { browser, backend: "playwright", detail: browser.version(), endpoint: "" };
  } catch (error) {
    try {
      const browser = await chromium.launch({ headless: true, args });
      return { browser, backend: "playwright", detail: browser.version(), endpoint: "" };
    } catch {
      throw new Error(
        `Playwright Chromium could not launch (run 'npx playwright install chromium'): ${error.message}`,
      );
    }
  }
}

export async function openBrowser({ log = false } = {}) {
  loadDotEnv();
  const preference = (process.env.BROWSER_BACKEND || "auto").toLowerCase();
  // Headless Playwright is the default so tests never open windows or steal
  // focus. Use CDP only when asked: an explicit CHROMIUM_CDP_URL (e.g. the
  // remote chromium.dev), or BROWSER_BACKEND=cdp (which also allows the
  // default local 127.0.0.1:9222).
  const cdpRequested =
    preference === "cdp" || (preference === "auto" && Boolean(process.env.CHROMIUM_CDP_URL));
  if (preference !== "playwright" && cdpRequested) {
    try {
      const opened = await connectCdp();
      if (log) console.error(`browser: CDP ${opened.endpoint} (${opened.detail})`);
      return opened;
    } catch (error) {
      if (preference === "cdp") {
        throw new Error(`CDP browser unavailable: ${error.message}`);
      }
      if (log) {
        console.error(`browser: CDP unavailable (${error.message}); using Playwright Chromium`);
      }
    }
  }
  const opened = await launchPlaywright();
  if (log) console.error(`browser: headless Chromium (${opened.detail})`);
  return opened;
}
