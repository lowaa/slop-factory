// Shared by src/theme.ts and the blocking pre-paint script that vite.config.mjs
// emits as theme.js. Keep this file plain JavaScript with no imports: the build
// strips the `export` keywords before injecting it into index.html's head.

export const THEME_KEY = "slop-bot.theme";

export const THEME_VALUES = ["system", "light", "dark"];

export function parseTheme(value) {
  return value === "light" || value === "dark" || value === "system" ? value : "system";
}

export function readStoredTheme() {
  try {
    return parseTheme(window.localStorage.getItem(THEME_KEY));
  } catch {
    return "system";
  }
}

export function applyTheme(value) {
  document.documentElement.dataset.theme = parseTheme(value);
}
