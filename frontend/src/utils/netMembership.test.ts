import { describe, expect, it } from 'vitest';
import { containerNetworks, isOnNetwork, sumLivePoints } from './netMembership';

describe('containerNetworks', () => {
  it('prefers the explicit networks list', () => {
    expect(
      containerNetworks({ id: '1', name: 'a', networks: ['web', 'db'], network_mode: 'web' }),
    ).toEqual(['web', 'db']);
  });

  it('falls back to the nerdctl label when the list is absent', () => {
    expect(
      containerNetworks({
        id: '1',
        name: 'a',
        labels: { 'nerdctl/networks': '["proj_net","extra"]' },
        network_mode: 'proj_net',
      }),
    ).toEqual(['proj_net', 'extra']);
  });

  it('falls back to network_mode when the label is missing or broken', () => {
    expect(containerNetworks({ id: '1', name: 'a', network_mode: 'bridge' })).toEqual(['bridge']);
    expect(
      containerNetworks({ id: '1', name: 'a', labels: { 'nerdctl/networks': 'not json' }, network_mode: 'x' }),
    ).toEqual(['x']);
  });
});

describe('isOnNetwork', () => {
  it('matches multi-homed containers on any attachment', () => {
    const c = { id: '1', name: 'a', networks: ['frontend', 'backend'] };
    expect(isOnNetwork(c, 'backend')).toBe(true);
    expect(isOnNetwork(c, 'other')).toBe(false);
    expect(isOnNetwork(c, '')).toBe(false);
  });
});

describe('sumLivePoints', () => {
  it('sums container rates into one series per 30s bucket', () => {
    const a = { points: [{ t: 0, rx: 10, tx: 1 }, { t: 31_000, rx: 20, tx: 2 }] };
    const b = { points: [{ t: 5_000, rx: 5, tx: 0.5 }] };
    expect(sumLivePoints([a, b])).toEqual([
      { t: 0, rx: 15, tx: 1.5 },
      { t: 30_000, rx: 20, tx: 2 },
    ]);
  });

  it('returns empty input unchanged', () => {
    expect(sumLivePoints([])).toEqual([]);
  });
});
