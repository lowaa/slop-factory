// Shared by src/theme.ts and the blocking pre-paint script that vite.config.mjs
// emits as theme.js. Keep this file plain JavaScript with no imports: the build
// strips the `export` keywords before injecting it into index.html's head.

const THEME_KEY = "slop-bot.theme";

const THEME_VALUES = ["system", "light", "dark"];

function parseTheme(value) {
  return value === "light" || value === "dark" || value === "system" ? value : "system";
}

function readStoredTheme() {
  try {
    return parseTheme(window.localStorage.getItem(THEME_KEY));
  } catch {
    return "system";
  }
}

function applyTheme(value) {
  document.documentElement.dataset.theme = parseTheme(value);
}
applyTheme(readStoredTheme());
