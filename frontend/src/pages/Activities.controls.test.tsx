import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import '@testing-library/jest-dom/vitest';
import type { Activity } from '../types/activity';

const hostState = vi.hoisted(() => ({
  currentHost: { id: 'host-1' } as { id: string } | null,
  hosts: [{ id: 'host-1', name: 'worker-a', status: 'online' }] as { id: string; name: string; status: string }[],
}));

const get = vi.hoisted(() => vi.fn());

vi.mock('../services/api', () => ({ default: { get, defaults: { baseURL: '/api/v1' } } }));
vi.mock('../contexts/HostContext', () => ({ useHost: () => hostState }));
// The feed has its own suite; stubbing it keeps this file about the summary.
vi.mock('../components/ActivityTimeline', () => ({ ActivityTimeline: () => null }));

const { Activities } = await import('./Activities');

const row = (over: Partial<Activity>): Activity => ({
  ID: 1,
  CreatedAt: '2026-12-21T10:00:00Z',
  UpdatedAt: '2026-12-21T10:00:00Z',
  agent_id: 'host-1',
  agent_name: 'worker-a',
  type: 'container',
  action: 'start',
  severity: 'info',
  target_id: 'abc',
  target_name: 'api-1',
  actor: 'docker-engine',
  actor_type: 'engine',
  details: '',
  timestamp: '2026-12-21T10:00:00Z',
  ...over,
});

const STATS = { total_24h: 40, oom_kills: 1, crashes: 2, user_actions: 3 };

/** Routes the page's two calls so each test can answer them independently. */
const route = (activities: Activity[]) => {
  get.mockImplementation((url: string) =>
    url === '/activities/stats'
      ? Promise.resolve({ data: STATS })
      : Promise.resolve({ data: { activities, total: activities.length, page: 1, limit: 100 } }),
  );
};

/** The rendered summary section, so assertions can't accidentally read the timeline's text. */
const summarySection = () => {
  const el = document.querySelector('#activity-summary-heading')?.closest('section');
  if (!el) throw new Error('summary section not rendered');
  return el as HTMLElement;
};

describe('Activities summary', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    hostState.currentHost = { id: 'host-1' };
  });

  it('asks for the audit log page the summary is tallied from', async () => {
    route([row({})]);
    render(<Activities />);
    await waitFor(() => expect(get).toHaveBeenCalledWith('/activities', expect.anything()));

    const params = get.mock.calls.find(([url]) => url === '/activities')?.[1]?.params;
    expect(params).toMatchObject({ agent_id: 'host-1', page: 1 });
  });

  it('labels the host filter', async () => {
    route([row({})]);
    render(<Activities />);
    expect(await screen.findByLabelText('Filter activity by host')).toHaveValue('host-1');
  });

  it('derives actors, workload types and severity from the returned rows', async () => {
    route([
      row({ actor: 'docker-engine', type: 'container', severity: 'info', action: 'start', target_name: 'api-1' }),
      row({ actor: 'admin@example.com', actor_type: 'user', type: 'image', severity: 'warning', action: 'pull', target_name: 'nginx' }),
      row({ actor: 'admin@example.com', actor_type: 'user', type: 'container', severity: 'error', action: 'stop', target_name: 'worker-2' }),
      row({ actor: 'admin@example.com', actor_type: 'user', type: 'container', severity: 'warning', action: 'remove', target_name: 'old-image' }),
    ]);
    render(<Activities />);

    const actorChips = await screen.findAllByRole('button', { pressed: false });
    expect(actorChips.map((b) => b.textContent?.replace(/\s+/g, ' '))).toEqual(
      expect.arrayContaining(['admin@example.com3 entries', 'docker-engine1 entries']),
    );
    expect(await screen.findByTestId('activity-type-summary')).toHaveTextContent('container (3), image (1)');
    // Severity mix is tallied from the same rows, counts written as prose.
    expect(screen.getByText('warning')).toBeInTheDocument();
    expect(screen.getByText('2 entries')).toBeInTheDocument();
  });

  it('narrowing by actor changes what the summary reports', async () => {
    const user = userEvent.setup();
    route([
      row({ actor: 'docker-engine', action: 'start', target_name: 'api-1' }),
      row({ actor: 'admin@example.com', actor_type: 'user', severity: 'error', action: 'stop', target_name: 'worker-2' }),
    ]);
    render(<Activities />);

    await user.click(await screen.findByRole('button', { name: /admin@example\.com/ }));

    const count = await screen.findByTestId('activity-filter-count');
    expect(count).toHaveTextContent('Summary shows 1 of 2 loaded entries by actor admin@example.com');
    expect(screen.getByRole('button', { name: /admin@example\.com/ })).toHaveAttribute('aria-pressed', 'true');

    await waitFor(() => expect(summarySection()).toBeTruthy());
    const summary = summarySection();
    // Severity mix and type list follow the filter: only the error container row is left.
    expect(within(summary).getByText('container (1)')).toBeInTheDocument();
    expect(within(summary).getByText('error')).toBeInTheDocument();
    expect(within(summary).queryByText('warning')).toBeNull();
    expect(summary.querySelector('time[datetime="2026-12-21T10:00:00Z"]')).not.toBeNull();
  });

  it('lists every workload type and actor when nothing is filtered', async () => {
    route([
      row({ actor: 'docker-engine', type: 'container' }),
      row({ actor: 'admin@example.com', actor_type: 'user', type: 'image', action: 'pull' }),
    ]);
    render(<Activities />);
    await screen.findByTestId('activity-type-summary');
    await waitFor(() => expect(summarySection()).toBeTruthy());

    expect(screen.getByTestId('activity-type-summary')).toHaveTextContent('container (1), image (1)');
    // 'all' is the page's sentinel for "no workload type picked".
    expect(screen.getByLabelText('Narrow the summary by workload type')).toHaveValue('all');
    expect(screen.queryByTestId('activity-filter-count')).not.toBeInTheDocument();
  });

  it('clearing the filters restores the whole window', async () => {
    const user = userEvent.setup();
    route([
      row({ actor: 'docker-engine' }),
      row({ actor: 'admin@example.com', actor_type: 'user' }),
    ]);
    render(<Activities />);

    await user.click(await screen.findByRole('button', { name: /docker-engine/ }));
    await screen.findByTestId('activity-filter-count');
    await user.click(screen.getByRole('button', { name: 'Clear' }));

    expect(screen.queryByTestId('activity-filter-count')).not.toBeInTheDocument();
  });

  it('shows an empty state when the audit log has no rows', async () => {
    route([]);
    render(<Activities />);
    expect(await screen.findByText('No activity recorded yet')).toBeInTheDocument();
    expect(screen.getByText(/empty for worker-a/)).toBeInTheDocument();
  });

  it('says so when the summary request fails, without hiding the KPIs', async () => {
    get.mockImplementation((url: string) =>
      url === '/activities/stats'
        ? Promise.resolve({ data: STATS })
        : Promise.reject(Object.assign(new Error('boom'), { response: { status: 500 } })),
    );
    render(<Activities />);

    expect(await screen.findByRole('alert')).toHaveTextContent(/Could not load the recent-activity summary/);
    expect(screen.getByText('40')).toBeInTheDocument();
  });

  it('gives the newest entry an absolute timestamp for assistive tech', async () => {
    route([row({ timestamp: '2026-12-21T10:00:00Z' })]);
    render(<Activities />);
    const time = await screen.findByText('start api-1');
    expect(time).toBeInTheDocument();
    const el = document.querySelector('time[datetime="2026-12-21T10:00:00Z"]');
    expect(el).not.toBeNull();
  });

  it('declares the summary a live region because the page polls', async () => {
    route([row({})]);
    render(<Activities />);
    await screen.findByText('Who is doing what');
    expect(document.querySelector('#activity-summary-heading')?.closest('section')).toBeInTheDocument();
    expect(document.querySelector('[aria-live="polite"]')).not.toBeNull();
  });
});
