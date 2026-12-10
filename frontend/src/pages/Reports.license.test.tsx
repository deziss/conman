import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom/vitest';

const features = new Set<string>();

vi.mock('../contexts/LicenseContext', () => ({
  useLicense: () => ({ hasFeature: (f: string) => features.has(f) }),
}));

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({ currentHost: { id: 'host-1', name: 'prod-1' } }),
}));

const emptyImages = {
  from: '', to: '', step: 0,
  supported: { build_cache: true, disk_usage: true },
  summary: {
    built_count: 3, built_size: 1024, pulled_count: 2, loaded_count: 0,
    removed_count: 4, removed_size: 2048, prune_runs: 1, prune_reclaimed: 4096,
    images_count: 40, images_size: 8192, images_unique_size: 4096, layers_size: 0,
    unused_count: 12, unused_size: 1024, dangling_count: 3, dangling_size: 512,
  },
  build_cache: {
    total_size: 0, in_use_size: 0, reclaimable_size: 0, records: 0,
    created_bytes: 0, created_records: 0, reused_bytes: 0, reused_records: 0,
    removed_bytes: 0, removed_records: 0, pruned_reclaimed: 0,
  },
  events: [],
  unused: [],
};

vi.mock('../services/reports', () => ({
  REPORT_PATHS: { images: 'reports/images', containers: 'reports/containers', volumes: 'reports/volumes' },
  getImagesReport: vi.fn(() => Promise.resolve(emptyImages)),
  getContainersReport: vi.fn(() => Promise.resolve({ from: '', to: '', step: 0, containers: [] })),
  getVolumesReport: vi.fn(() => Promise.resolve({
    from: '', to: '', step: 0, supported: { sizes: true },
    summary: { count: 0, total_size: 0, unused_count: 0, unused_size: 0 }, volumes: [],
  })),
  getContainerSeries: vi.fn(),
}));

const { Reports } = await import('./Reports');

const renderPage = () =>
  render(
    <MemoryRouter initialEntries={['/reports']}>
      <Reports />
    </MemoryRouter>,
  );

describe('Reports page licence gate', () => {
  beforeEach(() => {
    features.clear();
  });

  it('shows the upgrade prompt on Community and makes no report requests', async () => {
    const reports = await import('../services/reports');
    renderPage();
    expect(screen.getByText(/Reports requires Pro/)).toBeInTheDocument();
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
    expect(reports.getImagesReport).not.toHaveBeenCalled();
  });

  it('renders the three report tabs on Pro and loads the images report', async () => {
    features.add('reports');
    renderPage();
    expect(screen.getByRole('tab', { name: 'Images' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Containers' })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Volumes' })).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText('Built')).toBeInTheDocument());
    expect(screen.getByText('Export CSV')).toBeInTheDocument();
  });
});
