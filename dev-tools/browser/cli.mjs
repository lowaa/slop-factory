import fs from "node:fs";
import path from "node:path";
import { contextOptionsFor, openBrowser } from "./lib.mjs";

function usage() {
  console.error(`usage:
  cli.mjs check
  cli.mjs shot <url> <out.png> [--viewport=desktop|mobile|WxH] [--full-page]
  cli.mjs eval <url> <expression> [--viewport=desktop|mobile|WxH]`);
  process.exit(2);
}

function parseArgs(args) {
  const positional = [];
  const options = {};
  for (const arg of args) {
    if (arg.startsWith("--")) {
      const [key, value = "true"] = arg.slice(2).split("=", 2);
      options[key] = value;
    } else {
      positional.push(arg);
    }
  }
  return { positional, options };
}

async function withPage(options, callback) {
  const opened = await openBrowser({ log: true });
  const context = await opened.browser.newContext(
    contextOptionsFor(options.viewport || "desktop"),
  );
  const page = await context.newPage();
  try {
    return await callback(page, opened);
  } finally {
    await context.close();
    await opened.browser.close();
  }
}

const [command, ...rest] = process.argv.slice(2);
if (!command || command === "-h" || command === "--help") usage();

if (command === "check") {
  const opened = await openBrowser({ log: false });
  console.log(`${opened.backend}: ${opened.detail}${opened.endpoint ? ` (${opened.endpoint})` : ""}`);
  await opened.browser.close();
} else if (command === "shot") {
  const { positional, options } = parseArgs(rest);
  const [url, out] = positional;
  if (!url || !out) usage();
  await withPage(options, async (page, opened) => {
    await page.goto(url, { waitUntil: "load" });
    fs.mkdirSync(path.dirname(path.resolve(out)), { recursive: true });
    await page.screenshot({
      path: out,
      fullPage: options["full-page"] === "true",
    });
    console.log(`screenshot (${opened.backend}): ${out}`);
  });
} else if (command === "eval") {
  const { positional, options } = parseArgs(rest);
  const [url, expression] = positional;
  if (!url || !expression) usage();
  await withPage(options, async (page) => {
    await page.goto(url, { waitUntil: "load" });
    const result = await page.evaluate(expression);
    console.log(JSON.stringify(result, null, 2));
  });
} else {
  usage();
}
