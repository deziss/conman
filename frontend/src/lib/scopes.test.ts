import { describe, expect, it } from 'vitest';
import {
  crossHostContainerPath,
  eventTone,
  filterEvents,
  filterScopes,
  formatAgo,
  groupScopes,
  namespaceDetailPath,
  prependEvent,
  scopeStreamUrl,
} from './scopes';
import { resolveRouteHost } from './hostResolution';
import { scopeEvents, scopeSummaries, HOST_A, HOST_B } from '../test/workloadFixtures';

describe('groupScopes', () => {
  it('orders groups by the plan order and skips empty kinds', () => {
    const groups = groupScopes(scopeSummaries);
    expect(groups.map((g) => g.label)).toEqual(['Kubernetes', 'Compose', 'Standalone']);
  });

  it('keeps the server order inside a group', () => {
    const extra = { ...scopeSummaries[0], key: 'k8s/prod/checkout', name: 'checkout' };
    const [k8s] = groupScopes([scopeSummaries[0], extra]);
    expect(k8s.scopes.map((s) => s.name)).toEqual(['payments', 'checkout']);
  });
});

describe('filterScopes', () => {
  it('filters by kind', () => {
    expect(filterScopes(scopeSummaries, { kind: 'compose' }).map((s) => s.name)).toEqual(['shop']);
  });

  it('filters by host id across multi-host scopes', () => {
    expect(filterScopes(scopeSummaries, { host: 'agent-b' }).map((s) => s.key)).toEqual([
      'compose/agent-b/shop',
      'standalone/agent-b',
    ]);
  });

  it('searches name, cluster and key case-insensitively', () => {
    expect(filterScopes(scopeSummaries, { query: 'PROD' }).map((s) => s.name)).toEqual(['payments']);
    expect(filterScopes(scopeSummaries, { query: '  shop ' }).map((s) => s.name)).toEqual(['shop']);
  });

  it('combines filters', () => {
    expect(filterScopes(scopeSummaries, { kind: 'standalone', host: 'agent-a' })).toEqual([]);
  });
});

describe('eventTone', () => {
  it('highlights oom, kill and non-zero die only', () => {
    expect(eventTone({ action: 'oom', exit_code: null })).toBe('critical');
    expect(eventTone({ action: 'kill', exit_code: null })).toBe('critical');
    expect(eventTone({ action: 'die', exit_code: 137 })).toBe('critical');
    expect(eventTone({ action: 'die', exit_code: 0 })).toBe('neutral');
    expect(eventTone({ action: 'start', exit_code: null })).toBe('neutral');
  });
});

describe('event list helpers', () => {
  it('filters by pod, container and action', () => {
    expect(filterEvents(scopeEvents, { action: 'die' })).toHaveLength(1);
    expect(filterEvents(scopeEvents, { pod: 'nope' })).toHaveLength(0);
    expect(filterEvents(scopeEvents, { container: 'payments-api' })).toHaveLength(2);
  });

  it('prepends live events and ignores duplicates', () => {
    const [first, second] = scopeEvents;
    const next = prependEvent([second], first);
    expect(next.map((e) => e.id)).toEqual([1, 2]);
    expect(prependEvent(next, first)).toBe(next);
  });

  it('caps the list length', () => {
    expect(prependEvent([scopeEvents[1]], scopeEvents[0], 1).map((e) => e.id)).toEqual([1]);
  });
});

describe('scopeStreamUrl', () => {
  it('uses wss on https pages and encodes the key and token', () => {
    const url = scopeStreamUrl({ key: 'k8s/prod/payments', token: 'a+b', protocol: 'https:', host: 'conman.test' });
    expect(url.startsWith('wss://conman.test/api/v1/scopes/events/stream?')).toBe(true);
    const qs = new URL(url).searchParams;
    expect(qs.get('key')).toBe('k8s/prod/payments');
    expect(qs.get('token')).toBe('a+b');
  });
});

describe('paths and formatting', () => {
  it('encodes scope keys in the details link', () => {
    expect(namespaceDetailPath('k8s/prod/payments')).toBe('/namespaces/view?key=k8s%2Fprod%2Fpayments');
  });

  it('builds the cross-host container route with an optional ns pin', () => {
    expect(crossHostContainerPath('agent-a', 'c1')).toBe('/hosts/agent-a/containers/c1');
    expect(crossHostContainerPath('agent-a', 'c1', 'k8s.io')).toBe('/hosts/agent-a/containers/c1?ns=k8s.io');
  });

  it('formats relative times and dashes for missing values', () => {
    const now = Date.parse('2026-12-11T12:00:00Z');
    expect(formatAgo('2026-12-11T11:59:30Z', now)).toBe('30s ago');
    expect(formatAgo('2026-12-11T11:00:00Z', now)).toBe('1h ago');
    expect(formatAgo(null, now)).toBe('—');
  });
});

describe('resolveRouteHost', () => {
  const hosts = [HOST_A, HOST_B];

  it('uses the route agent, not the global selection', () => {
    expect(resolveRouteHost(hosts, 'agent-b', HOST_A)).toBe(HOST_B);
  });

  it('falls back to the current host on the legacy route', () => {
    expect(resolveRouteHost(hosts, undefined, HOST_A)).toBe(HOST_A);
  });

  it('returns null for an unknown route agent rather than a different host', () => {
    expect(resolveRouteHost(hosts, 'agent-z', HOST_A)).toBeNull();
  });
});
