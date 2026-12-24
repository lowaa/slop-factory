import { applyTheme, parseTheme, readStoredTheme, THEME_KEY, type Theme } from "./theme_boot.js";

export { THEME_VALUES } from "./theme_boot.js";
export type { Theme };

export const THEME_LABELS: Record<Theme, string> = {
  system: "System",
  light: "Light",
  dark: "Dark",
};

// localStorage can be blocked or revoked at any time. Writes it refuses stay
// in memory for the rest of the visit, matching the console's preference store.
class ThemePersistence {
  private overlay: Theme | null = null;
  private lastArea: Storage | null = null;

  read(): Theme {
    return this.overlay ?? readStoredTheme();
  }

  write(theme: Theme): void {
    try {
      const area = window.localStorage;
      this.lastArea = area;
      area.setItem(THEME_KEY, theme);
      this.overlay = null;
    } catch {
      this.overlay = theme;
    }
  }

  // Returns true when a storage event is ours and the theme should be re-read.
  storageChanged(event: StorageEvent): boolean {
    if (!this.ours(event.storageArea)) return false;
    if (event.key !== null && event.key !== THEME_KEY) return false;
    this.overlay = null;
    return true;
  }

  private ours(area: Storage | null): boolean {
    if (area === null || area === this.lastArea) return true;
    try {
      const current = window.localStorage;
      this.lastArea = current;
      return area === current;
    } catch {
      return false;
    }
  }
}

export type ThemeListener = (theme: Theme) => void;

export class ThemeController {
  private readonly persistence = new ThemePersistence();
  private readonly listeners = new Set<ThemeListener>();
  private theme: Theme;

  constructor() {
    this.theme = this.persistence.read();
    // The pre-paint script already set this; applying it again keeps direct
    // module use (tests, other hosts) consistent.
    applyTheme(this.theme);
    window.addEventListener("storage", this.onStorage);
  }

  get current(): Theme {
    return this.theme;
  }

  select(theme: Theme): void {
    const next = parseTheme(theme);
    if (next === this.theme) return;
    this.persistence.write(next);
    this.set(next);
  }

  subscribe(listener: ThemeListener): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  private readonly onStorage = (event: StorageEvent): void => {
    if (!this.persistence.storageChanged(event)) return;
    this.set(this.persistence.read());
  };

  private set(theme: Theme): void {
    const changed = theme !== this.theme;
    this.theme = theme;
    applyTheme(theme);
    if (!changed) return;
    for (const listener of this.listeners) listener(theme);
  }
}
