import { describe, it, expect } from 'vitest';
import { formatUptime, formatStartedAt } from './uptime';

// A fixed "now" keeps every assertion deterministic.
const NOW = Date.UTC(2026, 11, 19, 12, 0, 0); // 2026-12-19T12:00:00Z
const NOW_SEC = Math.floor(NOW / 1000);

describe('formatUptime', () => {
  it('renders seconds only under a minute', () => {
    expect(formatUptime(NOW_SEC - 46, NOW)).toBe('46s');
    expect(formatUptime(NOW_SEC - 59, NOW)).toBe('59s');
  });

  it('rolls into minutes at 60 seconds', () => {
    expect(formatUptime(NOW_SEC - 60, NOW)).toBe('1m 0s');
    expect(formatUptime(NOW_SEC - 90, NOW)).toBe('1m 30s');
    expect(formatUptime(NOW_SEC - 3_599, NOW)).toBe('59m 59s');
  });

  it('renders at most two units, largest first', () => {
    expect(formatUptime(NOW_SEC - 3_600, NOW)).toBe('1h 0m');
    expect(formatUptime(NOW_SEC - (2 * 3_600 + 11 * 60), NOW)).toBe('2h 11m');
    expect(formatUptime(NOW_SEC - (23 * 3_600 + 59 * 60), NOW)).toBe('23h 59m');
  });

  it('rolls into days at 24 hours and drops the minutes', () => {
    expect(formatUptime(NOW_SEC - 86_400, NOW)).toBe('1d 0h');
    expect(formatUptime(NOW_SEC - (3 * 86_400 + 4 * 3_600), NOW)).toBe('3d 4h');
    expect(formatUptime(NOW_SEC - (400 * 86_400 + 7 * 3_600), NOW)).toBe('400d 7h');
  });

  it('accepts millisecond epochs as well as seconds', () => {
    expect(formatUptime(NOW - 7_200_000, NOW)).toBe('2h 0m');
    expect(formatUptime(NOW_SEC - 7_200, NOW)).toBe('2h 0m');
  });

  it('accepts numeric strings from JSON payloads', () => {
    expect(formatUptime(String(NOW_SEC - 120), NOW)).toBe('2m 0s');
  });

  it('shows an em dash instead of a fake zero for missing or invalid input', () => {
    expect(formatUptime(null, NOW)).toBe('—');
    expect(formatUptime(undefined, NOW)).toBe('—');
    expect(formatUptime(0, NOW)).toBe('—');
    expect(formatUptime(-1, NOW)).toBe('—');
    expect(formatUptime('not-a-number', NOW)).toBe('—');
    expect(formatUptime(NaN, NOW)).toBe('—');
    expect(formatUptime(Infinity, NOW)).toBe('—');
  });

  it('shows an em dash for a clock in the future rather than negative time', () => {
    expect(formatUptime(NOW_SEC + 300, NOW)).toBe('—');
    expect(formatUptime(NOW + 300_000, NOW)).toBe('—');
  });

  it('defaults to wall-clock time', () => {
    expect(formatUptime(NOW_SEC)).toMatch(/^(?:\d+(?:d \d+h|\d+h \d+m|\d+m \d+s|\d+s)|—)$/);
  });
});

describe('formatStartedAt', () => {
  it('labels the absolute start time for a tooltip', () => {
    // Rendering depends on locale and the machine timezone, so the assertion
    // covers the contract the tooltip needs, not the exact glyphs.
    expect(formatStartedAt(NOW_SEC)).toMatch(/^Since /);
    expect(formatStartedAt(NOW_SEC)).toContain('2026');
  });

  it('accepts millisecond epochs', () => {
    expect(formatStartedAt(NOW)).toBe(formatStartedAt(NOW_SEC));
  });

  it('returns null rather than "Invalid Date" for unusable input', () => {
    expect(formatStartedAt(null)).toBeNull();
    expect(formatStartedAt(undefined)).toBeNull();
    expect(formatStartedAt(0)).toBeNull();
    expect(formatStartedAt('nope')).toBeNull();
  });
});
