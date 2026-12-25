import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { THEME_KEY, parseTheme } from "./theme_boot.js";

// The theme storage key lives in two places by design: here (the
// pre-bundle boot script, which must run before the bundle exists) and
// in web-console's theme.ts, which persists through @slop-factory/storage.
// web-kanban takes no @slop-factory/* dependency, so the key cannot be
// imported from one side. This test reads the other side's source and
// pins the two literals together: renaming the key in one place without
// the other fails here.
describe("theme key", () => {
  it("matches the key web-console persists under", () => {
    // npm runs this suite from the package root.
    const consoleTheme = readFileSync(
      join(process.cwd(), "../web-console/src/theme.ts"),
      "utf8",
    );
    const match = /key:\s*"([^"]+)"/.exec(consoleTheme);
    expect(match).not.toBeNull();
    expect(match?.[1]).toBe(THEME_KEY);
  });

  it("is the key the boot script reads and writes", () => {
    expect(THEME_KEY).toBe("slop-bot.theme");
  });

  it("parses stored values the same way the boot script does", () => {
    expect(parseTheme("light")).toBe("light");
    expect(parseTheme("dark")).toBe("dark");
    expect(parseTheme("system")).toBe("system");
    expect(parseTheme("neon")).toBe("system");
    expect(parseTheme(null)).toBe("system");
  });
});
