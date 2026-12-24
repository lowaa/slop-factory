import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { mockApi, ticket } from "./helpers.mjs";

const LIGHT_BG = "rgb(242, 244, 248)";
const DARK_BG = "rgb(16, 20, 28)";

function themeTickets() {
  return [
    ticket({ id: "1", title: "Theme selector ticket", status: "open" }),
    ticket({ id: "2", title: "Second ticket", status: "in_progress" }),
  ];
}

async function installApi(page) {
  const api = mockApi(themeTickets());
  await api.install(page);
}

async function openAppearance(page) {
  await page.getByTestId("appearance-button").click();
  const dialog = page.getByTestId("appearance-dialog");
  await expect(dialog).toBeVisible();
  return dialog;
}

async function expectTheme(page, theme, background) {
  await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
  await expect(page.locator("body")).toHaveCSS("background-color", background);
}

test("system preference drives the theme when no override is stored", async ({ page }) => {
  await installApi(page);
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/");
  await expectTheme(page, "system", LIGHT_BG);
  expect(await page.evaluate(() => localStorage.getItem("slop-bot.theme"))).toBeNull();

  await page.emulateMedia({ colorScheme: "dark" });
  await expectTheme(page, "system", DARK_BG);
});

test("explicit Light and Dark overrides beat the system preference", async ({ page }) => {
  await installApi(page);
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto("/");
  await expectTheme(page, "system", DARK_BG);

  await openAppearance(page);
  await page.getByTestId("appearance-light").check();
  await expectTheme(page, "light", LIGHT_BG);
  expect(await page.evaluate(() => localStorage.getItem("slop-bot.theme"))).toBe("light");

  await page.emulateMedia({ colorScheme: "light" });
  await page.getByTestId("appearance-dark").check();
  await expectTheme(page, "dark", DARK_BG);
  expect(await page.evaluate(() => localStorage.getItem("slop-bot.theme"))).toBe("dark");
});

test("the selected theme persists across reload and is reflected in the selector", async ({ page }) => {
  await installApi(page);
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/");

  await openAppearance(page);
  await page.getByTestId("appearance-dark").check();
  await expectTheme(page, "dark", DARK_BG);

  await page.reload();
  await expectTheme(page, "dark", DARK_BG);
  await openAppearance(page);
  await expect(page.getByTestId("appearance-dark")).toBeChecked();
  await expect(page.getByTestId("appearance-light")).not.toBeChecked();
  await expect(page.getByTestId("appearance-system")).not.toBeChecked();

  await page.getByTestId("appearance-system").check();
  await page.getByTestId("appearance-done").click();
  await page.reload();
  await expectTheme(page, "system", LIGHT_BG);
  await openAppearance(page);
  await expect(page.getByTestId("appearance-system")).toBeChecked();
  expect(await page.evaluate(() => localStorage.getItem("slop-bot.theme"))).toBe("system");
});

test("blocked localStorage does not break page load and keeps the choice in memory", async ({ page }) => {
  const pageErrors = [];
  page.on("pageerror", (error) => pageErrors.push(error.message));

  await page.addInitScript(() => {
    Object.defineProperty(window, "localStorage", {
      configurable: true,
      get() {
        throw new DOMException("storage is blocked", "SecurityError");
      },
    });
  });
  await installApi(page);
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/");

  await expect(page.getByTestId("board")).toBeVisible();
  await expectTheme(page, "system", LIGHT_BG);

  await openAppearance(page);
  await page.getByTestId("appearance-dark").check();
  await expectTheme(page, "dark", DARK_BG);
  await page.getByTestId("appearance-done").click();

  await openAppearance(page);
  await expect(page.getByTestId("appearance-dark")).toBeChecked();
  await expectTheme(page, "dark", DARK_BG);
  expect(pageErrors).toEqual([]);
});

const firstPaintScenarios = [
  {
    name: "stored dark theme with a light OS preference",
    os: "light",
    stored: "dark",
    theme: "dark",
    background: DARK_BG,
  },
  {
    name: "stored light theme with a dark OS preference",
    os: "dark",
    stored: "light",
    theme: "light",
    background: LIGHT_BG,
  },
  {
    name: "system preference with no stored choice",
    os: "dark",
    stored: null,
    theme: "system",
    background: DARK_BG,
  },
];

for (const scenario of firstPaintScenarios) {
  test(`applies theme before app JS loads: ${scenario.name}`, async ({ page }) => {
    await installApi(page);
    await page.emulateMedia({ colorScheme: scenario.os });
    if (scenario.stored !== null) {
      await page.addInitScript((value) => localStorage.setItem("slop-bot.theme", value), scenario.stored);
    }

    let releaseMain;
    const mainGate = new Promise((resolve) => {
      releaseMain = resolve;
    });
    await page.route(/(?:\/src\/main\.ts|\/assets\/index-[^/?]+\.js)(?:\?.*)?$/, async (route) => {
      await mainGate;
      return route.continue();
    });

    await page.goto("/", { waitUntil: "commit" });
    await page.waitForFunction(() => {
      if (!document.body || !document.documentElement.dataset.theme) return false;
      const background = getComputedStyle(document.body).backgroundColor;
      return background !== "" && background !== "rgba(0, 0, 0, 0)";
    });

    const atFirstPaint = await page.evaluate(() => ({
      theme: document.documentElement.dataset.theme,
      background: getComputedStyle(document.body).backgroundColor,
    }));
    expect(atFirstPaint).toEqual({ theme: scenario.theme, background: scenario.background });

    releaseMain();
    await expect(page.getByTestId("board")).toBeVisible();
  });
}

test("appearance selector is keyboard operable with a visible focus state", async ({ page, isMobile }) => {
  test.skip(isMobile, "keyboard radio navigation is checked on desktop");

  await installApi(page);
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/");
  await expect(page.getByTestId("board")).toBeVisible();

  for (let presses = 0; presses < 20; presses++) {
    await page.keyboard.press("Tab");
    const focused = await page.evaluate(() => document.activeElement?.getAttribute("data-testid"));
    if (focused === "appearance-button") break;
  }
  await expect(page.getByTestId("appearance-button")).toBeFocused();
  await page.keyboard.press("Enter");

  const dialog = page.getByTestId("appearance-dialog");
  await expect(dialog).toBeVisible();
  const systemRadio = page.getByTestId("appearance-system");
  await expect(systemRadio).toBeFocused();

  const focusOutline = await systemRadio.evaluate((input) => {
    const style = getComputedStyle(input.closest("label"));
    return { style: style.outlineStyle, width: style.outlineWidth };
  });
  expect(focusOutline.style).not.toBe("none");
  expect(focusOutline.width).not.toBe("0px");

  await page.keyboard.press("ArrowRight");
  await expect(page.getByTestId("appearance-light")).toBeChecked();
  await expectTheme(page, "light", LIGHT_BG);

  await page.keyboard.press("ArrowRight");
  await expect(page.getByTestId("appearance-dark")).toBeChecked();
  await expectTheme(page, "dark", DARK_BG);

  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
});

test("cross-tab storage changes update the theme without reload", async ({ page, context }) => {
  await installApi(page);
  await page.emulateMedia({ colorScheme: "light" });
  await page.goto("/");
  await expect(page.getByTestId("board")).toBeVisible();

  const other = await context.newPage();
  await installApi(other);
  await other.goto("/");
  await expect(other.getByTestId("board")).toBeVisible();

  await openAppearance(page);
  await page.getByTestId("appearance-dark").check();
  await expectTheme(page, "dark", DARK_BG);
  await expectTheme(other, "dark", DARK_BG);

  await openAppearance(other);
  await other.getByTestId("appearance-light").check();
  await expectTheme(page, "light", LIGHT_BG);
  await expectTheme(other, "light", LIGHT_BG);

  await other.close();
});

test.describe("mobile appearance selector", () => {
  test.skip(({ isMobile }) => !isMobile, "mobile viewport check");

  test("header control and radio group fit the viewport and persist", async ({ page }) => {
    await installApi(page);
    await page.emulateMedia({ colorScheme: "light" });
    await page.goto("/");
    await expect(page.getByTestId("board")).toBeVisible();

    const button = page.getByTestId("appearance-button");
    const buttonBox = await button.boundingBox();
    expect(buttonBox.height).toBeGreaterThanOrEqual(40);

    await button.click();
    const dialog = page.getByTestId("appearance-dialog");
    await expect(dialog).toBeVisible();
    const box = await dialog.boundingBox();
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.y).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(390.5);
    expect(box.y + box.height).toBeLessThanOrEqual(844.5);

    const option = page.locator("label.appearance__option").filter({ has: page.getByTestId("appearance-dark") });
    const optionBox = await option.boundingBox();
    expect(optionBox.height).toBeGreaterThanOrEqual(40);

    await page.getByTestId("appearance-dark").check();
    await expectTheme(page, "dark", DARK_BG);

    const doneBox = await page.getByTestId("appearance-done").boundingBox();
    expect(doneBox.height).toBeGreaterThanOrEqual(40);
    await page.getByTestId("appearance-done").click();
    await expect(dialog).toBeHidden();

    await page.reload();
    await expectTheme(page, "dark", DARK_BG);
  });
});
