import { useEffect, useRef, useState } from 'react';
import api from '../services/api';

/** Derived per-sample network rate in bytes/sec. */
export interface NetPoint {
  /** epoch ms of the sample the rate was derived from */
  t: number;
  rx: number;
  tx: number;
}

export interface NetContainerSeries {
  id: string;
  name: string;
  points: NetPoint[];
}

interface RawMetricRow {
  Time: string;
  AgentID: string;
  ContainerID: string;
  ContainerName: string;
  NetworkRx: number;
  NetworkTx: number;
}

interface RawSample {
  t: number;
  rx: number;
  tx: number;
}

// The agent stores cumulative counters; rates come from consecutive samples.
const BACKFILL_LIMIT = 1500; // rows folded in on first load
const TAIL_LIMIT = 600;      // rows requested on later polls
const OVERLAP_MS = 60_000;   // window re-read each poll (rates dedupe by time)
const MAX_POINTS = 720;      // ~6h of 30s samples per container

/**
 * Live + historical network throughput for every container on one agent.
 *
 * History comes from the stored raw metrics (backfilled on first load), and
 * the view stays live by appending newer rows on each poll. Rates are derived
 * client-side from the cumulative counters, so this works on every licence
 * and needs no reports feature flag.
 */
export function useNetThroughput(
  agentId: string | undefined,
  pollMs = 15_000,
): Record<string, NetContainerSeries> {
  const [series, setSeries] = useState<Record<string, NetContainerSeries>>({});
  // Last raw cumulative sample per container, kept across polls so the first
  // row of the next poll still yields a rate.
  const prevRef = useRef<Record<string, RawSample>>({});
  const newestRef = useRef<number>(0);
  const bootedRef = useRef<string>('');

  useEffect(() => {
    if (!agentId) return;
    let cancelled = false;
    // Reset when switching hosts so stale containers never linger.
    if (bootedRef.current !== agentId) {
      bootedRef.current = agentId;
      prevRef.current = {};
      newestRef.current = 0;
      setSeries({});
    }

    const ingest = (rows: RawMetricRow[]) => {
      const byContainer = new Map<string, { name: string; rows: RawSample[] }>();
      let newest = newestRef.current;
      for (const r of rows) {
        const t = Date.parse(r.Time);
        if (!Number.isFinite(t) || !r.ContainerID) continue;
        if (t > newest) newest = t;
        const entry = byContainer.get(r.ContainerID) || { name: r.ContainerName, rows: [] };
        entry.rows.push({ t, rx: r.NetworkRx || 0, tx: r.NetworkTx || 0 });
        byContainer.set(r.ContainerID, entry);
      }
      newestRef.current = newest;

      setSeries((old) => {
        const next = { ...old };
        for (const [id, entry] of byContainer) {
          entry.rows.sort((a, b) => a.t - b.t);
          const points = [...(next[id]?.points || [])];
          let prev: RawSample | undefined = prevRef.current[id];
          for (const s of entry.rows) {
            if (prev && s.t > prev.t) {
              const dt = (s.t - prev.t) / 1000;
              if (dt > 0) {
                points.push({
                  t: s.t,
                  rx: Math.max(0, (s.rx - prev.rx) / dt),
                  tx: Math.max(0, (s.tx - prev.tx) / dt),
                });
              }
            }
            if (!prev || s.t >= prev.t) prev = s;
          }
          if (prev) prevRef.current[id] = prev;
          if (points.length > 0) {
            next[id] = { id, name: entry.name, points: points.slice(-MAX_POINTS) };
          }
        }
        return next;
      });
    };

    const load = async () => {
      try {
        const params: Record<string, string | number> = newestRef.current
          ? { from: new Date(newestRef.current - OVERLAP_MS).toISOString(), limit: TAIL_LIMIT }
          : { limit: BACKFILL_LIMIT };
        const { data } = await api.get<RawMetricRow[]>(`/agents/${agentId}/metrics`, { params });
        if (cancelled || !Array.isArray(data)) return;
        ingest(data);
      } catch {
        // Transient failure: keep the history we already have.
      }
    };

    load();
    const timer = setInterval(load, pollMs);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [agentId, pollMs]);

  return series;
}

/** Format a bytes/sec rate for display. */
export function formatRate(bytesPerSec: number): string {
  if (!bytesPerSec || bytesPerSec <= 0) return '0 B/s';
  const units = ['B/s', 'KB/s', 'MB/s', 'GB/s'];
  let v = bytesPerSec;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i += 1;
  }
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(1)} ${units[i]}`;
}
