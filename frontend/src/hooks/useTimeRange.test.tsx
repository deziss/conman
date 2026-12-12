import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router-dom';
import {
  parseTimeRange,
  rangeQuery,
  rangeLabel,
  rangeSpanSeconds,
  validateCustomRange,
  useTimeRange,
} from './useTimeRange';
import '@testing-library/jest-dom/vitest';

const params = (s: string) => new URLSearchParams(s);

// validateCustomRange refuses a window that ends after "now", and the custom
// fixtures below are dated 2026-12-01/02. Pin the clock (Date only, so timers
// stay real) so the suite means the same thing on every day, not just once the
// calendar has moved past those dates.
beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(new Date('2026-12-10T12:00:00Z'));
});
afterEach(() => {
  vi.useRealTimers();
});

describe('parseTimeRange', () => {
  it('defaults to 24h when no range is given', () => {
    expect(parseTimeRange(params(''))).toEqual({ kind: 'preset', preset: '24h' });
  });

  it('accepts each preset and rejects unknown ones', () => {
    for (const p of ['1h', '3h', '6h', '12h', '24h', '7d', '30d']) {
      expect(parseTimeRange(params(`range=${p}`))).toEqual({ kind: 'preset', preset: p });
    }
    expect(parseTimeRange(params('range=2y'))).toEqual({ kind: 'preset', preset: '24h' });
  });

  it('uses a valid custom window and normalises it to ISO', () => {
    const r = parseTimeRange(params('from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z'));
    expect(r).toEqual({ kind: 'custom', from: '2026-12-01T00:00:00.000Z', to: '2026-12-02T00:00:00.000Z' });
  });

  it('falls back to the default when the custom window is invalid', () => {
    // to <= from
    expect(parseTimeRange(params('from=2026-12-02T00:00:00Z&to=2026-12-01T00:00:00Z&range=7d')))
      .toEqual({ kind: 'preset', preset: '7d' });
    // span beyond 400 days
    expect(parseTimeRange(params('from=2020-01-01T00:00:00Z&to=2026-12-01T00:00:00Z')))
      .toEqual({ kind: 'preset', preset: '24h' });
  });
});

describe('query, label and span helpers', () => {
  it('builds the API query for each kind', () => {
    expect(rangeQuery({ kind: 'preset', preset: '3h' })).toEqual({ range: '3h' });
    expect(rangeQuery({ kind: 'custom', from: 'a', to: 'b' })).toEqual({ from: 'a', to: 'b' });
  });

  it('produces filename-safe labels', () => {
    expect(rangeLabel({ kind: 'preset', preset: '30d' })).toBe('30d');
    expect(rangeLabel({ kind: 'custom', from: '2026-12-01T09:30:00.000Z', to: '2026-12-02T09:30:00.000Z' }))
      .toBe('custom-202612010930-202612020930');
  });

  it('computes span seconds', () => {
    expect(rangeSpanSeconds({ kind: 'preset', preset: '1h' })).toBe(3600);
    expect(rangeSpanSeconds({ kind: 'custom', from: '2026-12-01T00:00:00Z', to: '2026-12-01T06:00:00Z' })).toBe(6 * 3600);
  });
});

describe('validateCustomRange', () => {
  it('rejects reversed, unparsable and future windows', () => {
    expect(validateCustomRange('2026-12-02T00:00:00Z', '2026-12-01T00:00:00Z')).toMatch(/after the start/);
    expect(validateCustomRange('nope', '2026-12-01T00:00:00Z')).toMatch(/start and an end/);
    const future = new Date(Date.now() + 86400_000).toISOString();
    expect(validateCustomRange(new Date(Date.now() - 3600_000).toISOString(), future)).toMatch(/future/);
  });

  it('accepts a normal window', () => {
    const now = Date.now();
    expect(validateCustomRange(new Date(now - 3600_000).toISOString(), new Date(now).toISOString())).toBeNull();
  });
});

describe('useTimeRange', () => {
  const Probe = () => {
    const { range, setPreset } = useTimeRange();
    const location = useLocation();
    return (
      <>
        <span data-testid="range">{range.kind === 'preset' ? range.preset : 'custom'}</span>
        <span data-testid="search">{location.search}</span>
        <button onClick={() => setPreset('7d')}>set 7d</button>
      </>
    );
  };

  it('reads the range from the URL and writes presets back', () => {
    render(
      <MemoryRouter initialEntries={['/reports?range=12h']}>
        <Probe />
      </MemoryRouter>,
    );
    expect(screen.getByTestId('range')).toHaveTextContent('12h');
    fireEvent.click(screen.getByText('set 7d'));
    expect(screen.getByTestId('range')).toHaveTextContent('7d');
    expect(screen.getByTestId('search')).toHaveTextContent('range=7d');
  });
});
