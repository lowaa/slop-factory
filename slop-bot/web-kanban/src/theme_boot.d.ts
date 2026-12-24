export type Theme = "system" | "light" | "dark";

export const THEME_KEY: string;
export const THEME_VALUES: readonly Theme[];
export function parseTheme(value: unknown): Theme;
export function readStoredTheme(): Theme;
export function applyTheme(value: unknown): void;
