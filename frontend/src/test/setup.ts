// The /vitest entrypoint registers the matchers on vitest's `expect`,
// which the bare import does not do.
import '@testing-library/jest-dom/vitest';
import { vi } from 'vitest';

// Mock ResizeObserver which is used by Recharts/ResponsiveContainer
globalThis.ResizeObserver = vi.fn().mockImplementation(() => ({
    observe: vi.fn(),
    unobserve: vi.fn(),
    disconnect: vi.fn(),
}));

// Mock window.matchMedia. Guarded so pure-logic suites can opt out of the DOM
// with `// @vitest-environment node` without this shared setup throwing.
if (typeof window !== 'undefined') {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation(query => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(), // deprecated
      removeListener: vi.fn(), // deprecated
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  });
}
