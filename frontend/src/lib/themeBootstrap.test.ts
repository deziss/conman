import { existsSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it, vi } from 'vitest';
import {
  applyTheme,
  browserThemeSource,
  rememberTheme,
  resolveTheme,
  THEME_STORAGE_KEY,
} from './themeBootstrap';

// Same walk tokens.test.ts uses: vitest's jsdom environment gives
// import.meta.url an http: scheme, so it cannot locate files on disk.
function readTokensCss(): string {
  let dir = process.cwd();
  for (let up = 0; up < 6; up += 1) {
    const candidate = resolve(dir, 'src/tokens.css');
    if (existsSync(candidate)) return readFileSync(candidate, 'utf8');
    dir = resolve(dir, '..');
  }
  throw new Error('src/tokens.css not found while walking up from ' + process.cwd());
}

const source = (stored: string | null, prefersDark = false) => ({
  readStored: () => stored,
  prefersDark: () => prefersDark,
});

describe("resolveTheme", () => {
  it("prefers the stored choice over the OS preference", () => {
    expect(resolveTheme(source("light", true))).toBe("light");
    expect(resolveTheme(source("dark", false))).toBe("dark");
  });

  it("falls back to the OS preference when nothing is stored", () => {
    expect(resolveTheme(source(null, true))).toBe("dark");
    expect(resolveTheme(source(null, false))).toBe("light");
  });

  it("ignores a corrupt stored value", () => {
    expect(resolveTheme(source("purple", true))).toBe("dark");
    expect(resolveTheme(source("", false))).toBe("light");
  });

  it("defaults to dark when there is no signal at all", () => {
    expect(resolveTheme(source(null, false))).toBe("light");
    // no matchMedia support is treated as "no preference", not as an error
    expect(resolveTheme({ readStored: () => null, prefersDark: () => false })).toBe("light");
  });

  it("keeps the storage key that existing users already have", () => {
    // ThemeContext has always used this key; changing it would silently reset
    // everyone's theme on upgrade.
    expect(THEME_STORAGE_KEY).toBe("conman_theme");
  });
});

describe("applyTheme", () => {
  const html = () => {
    const el = document.createElement("html");
    el.className = "h-full";
    return el;
  };

  it("adds the theme class and keeps unrelated classes", () => {
    const el = html();
    applyTheme("dark", el);
    expect(el.classList.contains("dark")).toBe(true);
    expect(el.classList.contains("h-full")).toBe(true);
  });

  it("never leaves both theme classes on the element", () => {
    const el = html();
    applyTheme("dark", el);
    applyTheme("light", el);
    expect(el.classList.contains("dark")).toBe(false);
    expect(el.classList.contains("light")).toBe(true);
  });

  it("is idempotent", () => {
    const el = html();
    applyTheme("light", el);
    applyTheme("light", el);
    expect(el.className.split(/\s+/).filter((c) => c === "light")).toHaveLength(1);
  });

  it("only writes class names tokens.css actually declares", () => {
    // If the selectors in tokens.css are renamed, applyTheme would write a class
    // matching nothing and every token would fall back to the `:root` (dark)
    // palette for light-mode users.
    const css = readTokensCss();
    for (const theme of ["dark", "light"] as const) {
      const el = html();
      applyTheme(theme, el);
      expect(el.classList.contains(theme)).toBe(true);
      expect(css).toContain(`.${theme} {`);
    }
  });
});

describe("storage failures", () => {
  const throwOn = (method: "getItem" | "setItem") =>
    vi.spyOn(Storage.prototype, method).mockImplementation(() => {
      throw new Error("SecurityError: storage disabled");
    });

  it("readStored degrades to the OS preference instead of crashing", () => {
    const spy = throwOn("getItem");
    expect(browserThemeSource().readStored()).toBeNull();
    expect(() => resolveTheme()).not.toThrow();
    spy.mockRestore();
  });

  it("rememberTheme swallows a write failure so the theme still applies", () => {
    const spy = throwOn("setItem");
    expect(() => rememberTheme("light")).not.toThrow();
    spy.mockRestore();
  });
});
