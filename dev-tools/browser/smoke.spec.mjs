import { test, expect } from "./fixture.mjs";

test("runs in the project viewport and applies mobile layout", async ({
  page,
  backend,
}, testInfo) => {
  expect(["cdp", "playwright"]).toContain(backend);
  await page.setContent(`<!doctype html>
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <style>
      body { margin: 0; }
      #probe { width: 100%; height: 20px; background: rgb(1, 2, 3); }
      @media (max-width: 600px) { #probe { background: rgb(4, 5, 6); } }
    </style>
    <div id="probe"></div>`);

  const expected = testInfo.project.use.viewport;
  const dims = await page.evaluate(() => ({
    innerWidth: window.innerWidth,
    background: getComputedStyle(document.querySelector("#probe")).backgroundColor,
  }));
  expect(dims.innerWidth).toBe(expected.width);
  expect(dims.background).toBe(
    expected.width <= 600 ? "rgb(4, 5, 6)" : "rgb(1, 2, 3)",
  );
});
