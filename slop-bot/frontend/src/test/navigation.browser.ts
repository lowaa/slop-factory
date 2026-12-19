import { chromium } from "playwright";
import { createServer } from "vite";
import { expect, it, onTestFinished } from "vitest";

it("uses touch navigation and browser history, and respects system and saved themes", async () => {
  const server = await createServer({ server: { host: "127.0.0.1", port: 0, hmr: false } });
  onTestFinished(() => server.close());
  await server.listen();
  const browser = await chromium.launch();
  onTestFinished(() => browser.close());
  const page = await browser.newPage({
    hasTouch: true, isMobile: true, viewport: { width: 320, height: 640 }, colorScheme: "dark",
  });
  const link = (name: string) => page.getByRole("link", { name });
  const scheme = () => page.locator("html").evaluate(html => getComputedStyle(html).colorScheme);
  const menu = link("Open navigation");
  await page.goto(server.resolvedUrls!.local[0]);
  await menu.waitFor();
  expect(await scheme()).toBe("dark");
  await page.emulateMedia({ colorScheme: "light" });
  await expect.poll(scheme).toBe("light");
  await menu.tap();
  await link("Conversations").waitFor();
  expect(await page.getByRole("main").count()).toBe(0);
  await page.getByRole("button", { name: "Back" }).tap();
  await menu.waitFor();
  expect(await menu.evaluate(el => el === document.activeElement)).toBe(true);

  await menu.tap();
  await link("Settings").tap();
  await page.getByLabel("Dark").tap();
  await expect.poll(scheme).toBe("dark");
  await page.reload();
  await page.getByLabel("Dark").waitFor();
  expect(await page.getByLabel("Dark").isChecked()).toBe(true);
  expect(await scheme()).toBe("dark");
  await page.goBack();
  await page.getByRole("heading", { name: "Global chat" }).waitFor();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
  await page.setViewportSize({ width: 1200, height: 760 });
  await page.getByRole("button", { name: "Collapse navigation" }).click();
  await link("Work").press("Enter");
  await page.getByRole("heading", { name: "Work", exact: true }).waitFor();
  expect(await page.getByRole("button", { name: "Expand navigation" }).isVisible()).toBe(true);
});
