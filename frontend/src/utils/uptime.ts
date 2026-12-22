/**
 * Uptime formatting for container tables.
 *
 * The containers grid has an "Uptime" column that used to render `container.status`
 * — Docker's status text — so every row read "running" under a header that already
 * said "running" in the State column. A column with a name and no data behind it is
 * worse than a missing column, because it teaches the reader to distrust headers.
 *
 * The data was always available: both the Docker path (`models.Container.Created`)
 * and the agent path (`AgentContainer.created`) carry a creation timestamp.
 */

/**
 * Formats an epoch timestamp as elapsed time, e.g. `3d 4h`, `2h 11m`, `46s`.
 *
 * Accepts seconds *or* milliseconds because the two container sources disagree:
 * the Docker model serialises Go's unix seconds while older agents report
 * millisecond epochs, and `containerMapper` already disambiguates with the same
 * 1e11 threshold. Non-positive or unparseable input yields an em dash rather
 * than `0s`, so a stopped container never looks like a freshly started one.
 */
export function formatUptime(created: number | string | null | undefined, now: number = Date.now()): string {
  const ts = typeof created === 'string' ? Number(created) : created;
  if (typeof ts !== 'number' || !Number.isFinite(ts) || ts <= 0) return '—';
  const ms = ts > 1e11 ? ts : ts * 1000;

  const elapsed = Math.floor((now - ms) / 1000);
  // A container whose clock is ahead of ours, or that is mid-create, has no
  // meaningful uptime yet.
  if (elapsed < 1) return '—';

  const d = Math.floor(elapsed / 86_400);
  const h = Math.floor((elapsed % 86_400) / 3_600);
  const m = Math.floor((elapsed % 3_600) / 60);
  const s = elapsed % 60;

  // Two units maximum, largest first: enough resolution to compare rows, short
  // enough that the column never wraps and breaks the table's row rhythm.
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

/**
 * Absolute start time for a tooltip, e.g. `19 Dec 2026, 21:04`.
 *
 * Uptime answers "how long"; when something restarted unexpectedly the operator
 * needs "since when". Returning null for unparseable input lets the caller omit
 * the title attribute instead of rendering "Invalid Date".
 */
export function formatStartedAt(created: number | string | null | undefined): string | null {
  const ts = typeof created === 'string' ? Number(created) : created;
  if (typeof ts !== 'number' || !Number.isFinite(ts) || ts <= 0) return null;
  const ms = ts > 1e11 ? ts : ts * 1000;
  const date = new Date(ms);
  if (Number.isNaN(date.getTime())) return null;

  const formatted = new Intl.DateTimeFormat(undefined, {
    day: '2-digit',
    month: 'short',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(date);
  return `Since ${formatted}`;
}
