import { chromium, type Browser, type CDPSession, type Page } from "playwright";
import { createServer, type ViteDevServer } from "vite";
import { expect } from "vitest";

const html = `<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1">
<div id="root"></div><script type="module" src="/src/test/phone_bench.tsx"></script>`;

const width = 360;
const height = 672;

// PhoneBench serves the pages that the phones open. Its tests share it, each
// with a phone of its own.
export class PhoneBench {
  readonly #server: ViteDevServer;
  readonly #browser: Browser;

  private constructor(server: ViteDevServer, browser: Browser) {
    this.#server = server;
    this.#browser = browser;
  }

  static async start() {
    const server = await createServer({
      server: { host: "127.0.0.1", port: 0, hmr: false },
      // Known before the first page asks: finding another dependency then
      // breaks the pages that are loading. Another test's server has its own.
      optimizeDeps: { entries: ["src/test/phone_bench.tsx"] },
      cacheDir: "node_modules/.vite/phone_bench",
    });
    await server.listen();
    const bench = new PhoneBench(server, await chromium.launch());
    // Vite makes everything ready for the first page, which on a busy machine
    // takes longer than a test waits for anything.
    const first = await bench.open("voice", "Conversation", 25_000);
    await first.page.close();
    return bench;
  }

  async close() {
    await this.#browser.close();
    await this.#server.close();
  }

  async open(bench: "voice" | "transcript", list: string, timeout = 8000) {
    const page = await this.#browser.newPage({ hasTouch: true, isMobile: true, deviceScaleFactor: 3, viewport: { width, height } });
    page.setDefaultTimeout(timeout);
    await page.route("**/phone_bench", route => route.fulfill({ contentType: "text/html", body: html }));
    await page.goto(this.#server.resolvedUrls!.local[0] + "phone_bench#" + bench);
    await page.getByRole("region", { name: list }).getByRole("article").first().waitFor();
    return new Phone(page, await page.context().newCDPSession(page), list);
  }
}

// Phone is someone reading a scrolling list with a finger.
export class Phone {
  readonly page: Page;
  readonly #touch: CDPSession;
  readonly #list: string;

  constructor(page: Page, touch: CDPSession, list: string) {
    this.page = page;
    this.#touch = touch;
    this.#list = list;
  }

  get list() {
    return this.page.getByRole("region", { name: this.#list });
  }

  // Resolves once what was changed has been laid out, and the scroll events of
  // that have been sent: those go out at the start of the frame after.
  frames() {
    return this.page.evaluate(async () => {
      for (let i = 0; i < 4; i++) await new Promise(requestAnimationFrame); // oxlint-disable-line no-await-in-loop -- one after another
    });
  }

  // drag moves the list by a finger, down the screen for what came before.
  async drag(distance: number) {
    const box = (await this.list.boundingBox())!;
    // Clear of the button to the latest, which is over the list.
    const x = box.x + 30;
    const from = distance > 0 ? box.y + 20 : box.y + box.height - 20;
    const steps = 10;
    await this.#touch.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y: from }] });
    for (let i = 1; i <= steps; i++) {
      // oxlint-disable-next-line no-await-in-loop -- one after another
      await this.#touch.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x, y: from + distance * i / steps }] });
    }
    await this.#touch.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await this.rests();
  }

  // The list goes on for a while after the finger has left. There is no
  // scrollend when the page has moved it meanwhile.
  private rests() {
    return this.list.evaluate(async node => {
      for (let still = 0, last = NaN; still < 10; last = node.scrollTop) {
        await new Promise(requestAnimationFrame); // oxlint-disable-line no-await-in-loop -- one after another
        still = node.scrollTop === last ? still + 1 : 0;
      }
    });
  }

  // resize is the browser's bars or the keyboard coming and going.
  async resize(by: number) {
    await this.page.setViewportSize({ width, height: height + by });
    await this.frames();
  }

  gap() {
    return this.list.evaluate(node => node.scrollHeight - node.clientHeight - node.scrollTop);
  }

  async isAtEnd(why: string) {
    await this.frames();
    expect(Math.abs(await this.gap()), why).toBeLessThan(2);
  }

  // reading picks the line at the middle of the list, and gives a check that it
  // hasn't moved on screen.
  async reading() {
    const line = await this.list.evaluateHandle(node => {
      const { left, top, width: across, height: down } = node.getBoundingClientRect();
      return document.elementFromPoint(left + across / 2, top + down / 2)!.closest("p, article")!;
    });
    const at = () => line.evaluate(node => node.getBoundingClientRect().top);
    const before = await at();
    return async (why: string) => {
      await this.frames();
      expect(Math.abs(await at() - before), why).toBeLessThan(1.5);
    };
  }
}
