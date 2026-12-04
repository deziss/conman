/**
 * Theme bootstrap.
 *
 * `ThemeContext` used to write `.dark`/`.light` onto <html> from a `useEffect`,
 * i.e. after React had already painted. Because `tokens.css` puts the dark
 * palette on `:root` (so an unstyled document can never render white-on-white),
 * that meant every light-mode user got one frame of the dark theme on each
 * reload. `main.tsx` calls `applyTheme(resolveTheme())` at module scope, which
 * runs before React renders.
 *
 * This is deliberately a plain module rather than an inline <script> in
 * index.html: an inline script would be blocked the day someone adds a CSP
 * without `unsafe-inline` at a proxy, which is common in the air-gapped
 * deployments this product targets. `docs/SECURITY.md` records that the Go
 * server sets no CSP of its own.
 */

export type Theme = "dark" | "light";

/** Same key ThemeContext has always used, so existing saves keep working. */
export const THEME_STORAGE_KEY = "conman_theme";

interface ThemeSource {
  readStored: () => string | null;
  prefersDark: () => boolean;
}

/**
 * Reads the real browser environment. Storage access is wrapped because
 * `localStorage` throws in some privacy configurations, and a theme lookup is
 * not worth taking the app down for.
 */
export function browserThemeSource(): ThemeSource {
  return {
    readStored: () => {
      try {
        return localStorage.getItem(THEME_STORAGE_KEY);
      } catch {
        return null;
      }
    },
    prefersDark: () =>
      typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-color-scheme: dark)").matches,
  };
}

/** Stored choice wins, then the OS preference, then dark. */
export function resolveTheme(source: ThemeSource = browserThemeSource()): Theme {
  const stored = source.readStored();
  if (stored === "dark" || stored === "light") return stored;
  return source.prefersDark() ? "dark" : "light";
}

/** Exactly one of the two classes is present on <html> afterwards. */
export function applyTheme(theme: Theme, root: HTMLElement = document.documentElement): void {
  root.classList.remove("dark", "light");
  root.classList.add(theme);
}

/** Persists the choice; ignored if storage is unavailable. */
export function rememberTheme(theme: Theme): void {
  try {
    localStorage.setItem(THEME_STORAGE_KEY, theme);
  } catch {
    /* private browsing / disabled storage: the class is still applied */
  }
}
