import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { describe, expect, it, vi, beforeEach } from 'vitest';

vi.mock('../services/api', () => ({
  default: { get: vi.fn(), post: vi.fn(), put: vi.fn(), delete: vi.fn() },
}));

vi.mock('../components/ContainerLogs', () => ({
  ContainerLogs: () => <div data-testid="logs-terminal" />,
}));

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({
    currentHost: { id: 'host-1', name: 'node-a' },
    hosts: [{ id: 'host-1', name: 'node-a' }],
  }),
}));

import api from '../services/api';
import { ContainerLogsPage } from './ContainerLogsPage';

const CONTAINER_ID = '121fe94dd8aaf0d42753d1a28b4a4c4a4d7c2a4a95877aad63b24f0805fc6e9f';

const renderPage = () =>
  render(
    <MemoryRouter initialEntries={[`/containers/${CONTAINER_ID}/logs?ns=prod`]}>
      <Routes>
        <Route path="/containers/:id/logs" element={<ContainerLogsPage />} />
      </Routes>
    </MemoryRouter>,
  );

describe('ContainerLogsPage', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.get).mockResolvedValue({ data: { Name: '/api-server' } });
  });

  it('renders exactly one h1 using the page-title convention', () => {
    renderPage();
    const headings = screen.getAllByRole('heading', { level: 1 });
    expect(headings).toHaveLength(1);
    expect(headings[0]).toHaveClass('page-title');
  });

  it('names the container the logs belong to, resolved from the API', async () => {
    renderPage();
    expect(await screen.findByText('api-server')).toBeInTheDocument();
    expect(api.get).toHaveBeenCalledWith(
      `/agents/host-1/containers/${CONTAINER_ID}`,
      { params: { ns: 'prod' } },
    );
  });

  it('falls back to the short id when the name lookup fails', async () => {
    vi.mocked(api.get).mockRejectedValue(new Error('boom'));
    renderPage();
    expect(await screen.findByText(CONTAINER_ID.substring(0, 12))).toBeInTheDocument();
  });

  it('still renders the terminal when the metadata lookup rejects', async () => {
    vi.mocked(api.get).mockRejectedValue(new Error('boom'));
    renderPage();
    await waitFor(() => {
      expect(screen.getByTestId('logs-terminal')).toBeInTheDocument();
    });
  });
});
