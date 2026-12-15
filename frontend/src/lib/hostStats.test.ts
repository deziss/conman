import { describe, it, expect } from 'vitest';
import { formatBytes, hostCounts, formatTimeAgo, hostGauges, loadColor } from './hostStats';

describe('formatBytes', () => {
  it('formats each unit with one decimal', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(1024)).toBe('1 KB');
    expect(formatBytes(1536)).toBe('1.5 KB');
    expect(formatBytes(10 * 1024 ** 3)).toBe('10 GB');
  });

  it('never produces NaN for missing or negative input', () => {
    // The dashboard card used to render "NaN undefined" for a zero value,
    // which reads as a real measurement rather than the absence of one.
    expect(formatBytes(undefined)).toBe('0 B');
    expect(formatBytes(-5)).toBe('0 B');
  });
});

describe('hostGauges', () => {
  it('marks every gauge unknown when the host has not reported', () => {
    const g = hostGauges(undefined, 12);
    expect(g.cpu.percent).toBeNull();
    expect(g.memory.percent).toBeNull();
    expect(g.disk.percent).toBeNull();
    expect(g.cpu.value).toBe('—');
    expect(g.memory.value).toBe('—');
    expect(g.disk.value).toBe('—');
  });

  it('renders used/total with the shared unit written once', () => {
    const g = hostGauges(
      {
        cpu_percent: 8.4,
        memory_used: 10 * 1024 ** 3,
        memory_total: 15 * 1024 ** 3,
        disk_used: 20 * 1024 ** 3,
        disk_total: 1000 * 1024 ** 3,
      },
      12,
    );
    expect(g.cpu.percent).toBe(8);
    expect(g.cpu.value).toBe('1/12 cores');
    expect(g.memory.value).toBe('10/15 GB');
    expect(g.disk.value).toBe('20/1000 GB');
  });

  it('keeps both units when the sides differ', () => {
    const g = hostGauges({ memory_used: 900 * 1024, memory_total: 2 * 1024 ** 3 }, 4);
    expect(g.memory.value).toBe('900 KB/2 GB');
  });

  it('treats a host with zero cores as an unknown CPU total, not a divide by zero', () => {
    const g = hostGauges({ cpu_percent: 50 }, 0);
    expect(g.cpu.percent).toBe(50);
    expect(g.cpu.value).toBe('—');
    expect(g.cpu.total).toBe('—');
  });
});

describe('hostCounts', () => {
  it('prefers the arrays over the server count fields', () => {
    const host = {
      id: 'h',
      name: 'h',
      status: 'healthy',
      running_containers: 99,
      total_containers: 99,
      image_count: 99,
      containers: [{ state: 'running' }, { state: 'exited' }],
      images: [{}, {}, {}],
    };
    expect(hostCounts(host)).toEqual({ running: 1, total: 2, images: 3 });
  });

  it('falls back to the count fields when the arrays are absent', () => {
    // The list response sends counts; the detail response sends arrays.
    const host = {
      id: 'h',
      name: 'h',
      status: 'healthy',
      running_containers: 4,
      total_containers: 7,
      image_count: 11,
    };
    expect(hostCounts(host)).toEqual({ running: 4, total: 7, images: 11 });
  });

  it('reports zeroes for a host with neither', () => {
    expect(hostCounts({ id: 'h', name: 'h', status: 'unknown' })).toEqual({
      running: 0,
      total: 0,
      images: 0,
    });
  });
});

describe('formatTimeAgo', () => {
  const iso = (msAgo: number) => new Date(Date.now() - msAgo).toISOString();

  it('says Never for absent or epoch-zero timestamps', () => {
    expect(formatTimeAgo(undefined)).toBe('Never');
    expect(formatTimeAgo('')).toBe('Never');
    expect(formatTimeAgo('0001-01-01T00:00:00Z')).toBe('Never');
  });

  it('buckets elapsed time', () => {
    expect(formatTimeAgo(iso(5_000))).toBe('Just now');
    expect(formatTimeAgo(iso(5 * 60_000))).toBe('5m ago');
    expect(formatTimeAgo(iso(3 * 3600_000))).toBe('3h ago');
    expect(formatTimeAgo(iso(2 * 86400_000))).toBe('2d ago');
  });
});

describe('loadColor', () => {
  it('stays neutral when the value is unknown', () => {
    expect(loadColor(null)).toBe('indigo');
    expect(loadColor(undefined)).toBe('indigo');
  });

  it('warns as load rises', () => {
    expect(loadColor(10, 'purple')).toBe('purple');
    expect(loadColor(80)).toBe('amber');
    expect(loadColor(95)).toBe('rose');
  });
});
