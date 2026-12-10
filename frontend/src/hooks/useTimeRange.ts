import { useCallback, useMemo } from 'react';
import { useSearchParams } from 'react-router-dom';

/**
 * Time range for history and reports, kept in the URL so a view can be
 * bookmarked and survives a reload:
 *
 *   ?range=24h            preset (default when absent or unknown)
 *   ?from=<RFC3339>&to=<RFC3339>   custom window, UTC ISO strings
 *
 * A custom window that fails validation (to <= from, unparsable, or wider than
 * the backend accepts) falls back to the default preset rather than sending a
 * request the API would reject.
 */

export const PRESET_RANGES = ['1h', '3h', '6h', '12h', '24h', '7d', '30d'] as const;
export type PresetRange = (typeof PRESET_RANGES)[number];
export const DEFAULT_PRESET: PresetRange = '24h';

export const PRESET_SECONDS: Record<PresetRange, number> = {
  '1h': 3600,
  '3h': 3 * 3600,
  '6h': 6 * 3600,
  '12h': 12 * 3600,
  '24h': 24 * 3600,
  '7d': 7 * 24 * 3600,
  '30d': 30 * 24 * 3600,
};

/** The API refuses spans wider than this (contract: 400d). */
export const MAX_SPAN_SECONDS = 400 * 24 * 3600;

export type TimeRange =
  | { kind: 'preset'; preset: PresetRange }
  | { kind: 'custom'; from: string; to: string };

export type RangeQuery = Record<string, string>;

export const isPresetRange = (value: string | null): value is PresetRange =>
  value !== null && (PRESET_RANGES as readonly string[]).includes(value);

/**
 * Validate a custom window. Returns an error message, or null when the window
 * is usable. Inputs are anything `Date.parse` accepts.
 */
export function validateCustomRange(fromIso: string, toIso: string): string | null {
  const from = Date.parse(fromIso);
  const to = Date.parse(toIso);
  if (!Number.isFinite(from) || !Number.isFinite(to)) return 'Enter a start and an end time.';
  if (to <= from) return 'The end time must be after the start time.';
  if ((to - from) / 1000 > MAX_SPAN_SECONDS) return 'The range can be at most 400 days.';
  if (to > Date.now() + 60_000) return 'The end time cannot be in the future.';
  return null;
}

export function parseTimeRange(params: URLSearchParams): TimeRange {
  const from = params.get('from');
  const to = params.get('to');
  if (from && to && validateCustomRange(from, to) === null) {
    return {
      kind: 'custom',
      from: new Date(from).toISOString(),
      to: new Date(to).toISOString(),
    };
  }
  const preset = params.get('range');
  if (isPresetRange(preset)) return { kind: 'preset', preset };
  return { kind: 'preset', preset: DEFAULT_PRESET };
}

/** Query parameters the reports/history API expects for a range. */
export function rangeQuery(range: TimeRange): RangeQuery {
  return range.kind === 'preset'
    ? { range: range.preset }
    : { from: range.from, to: range.to };
}

export function rangeSpanSeconds(range: TimeRange): number {
  if (range.kind === 'preset') return PRESET_SECONDS[range.preset];
  return (Date.parse(range.to) - Date.parse(range.from)) / 1000;
}

/** Short, filename-safe label: `24h`, or `custom-202612100900-202612110900`. */
export function rangeLabel(range: TimeRange): string {
  if (range.kind === 'preset') return range.preset;
  const compact = (iso: string) => iso.slice(0, 16).replace(/[-:T]/g, '');
  return `custom-${compact(range.from)}-${compact(range.to)}`;
}

/** `datetime-local` input value (local wall-clock, no zone) for an ISO instant. */
export function isoToLocalInput(iso: string): string {
  const d = new Date(iso);
  if (!Number.isFinite(d.getTime())) return '';
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** `datetime-local` value (local wall-clock) to a UTC ISO instant, or '' if invalid. */
export function localInputToIso(value: string): string {
  const d = new Date(value);
  return Number.isFinite(d.getTime()) ? d.toISOString() : '';
}

export function useTimeRange() {
  const [params, setParams] = useSearchParams();
  const range = useMemo(() => parseTimeRange(params), [params]);

  const setPreset = useCallback(
    (preset: PresetRange) => {
      setParams(prev => {
        const next = new URLSearchParams(prev);
        next.delete('from');
        next.delete('to');
        next.set('range', preset);
        return next;
      }, { replace: true });
    },
    [setParams],
  );

  const setCustom = useCallback(
    (fromIso: string, toIso: string) => {
      setParams(prev => {
        const next = new URLSearchParams(prev);
        next.delete('range');
        next.set('from', fromIso);
        next.set('to', toIso);
        return next;
      }, { replace: true });
    },
    [setParams],
  );

  const query = useMemo(() => rangeQuery(range), [range]);
  return { range, query, setPreset, setCustom };
}
