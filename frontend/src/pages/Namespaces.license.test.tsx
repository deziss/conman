import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';
import { scopeSummaries } from '../test/workloadFixtures';

// The namespace view is a Community feature (`workloads`). Without the entitlement
// it must neither poll the scope API nor render the data.

const get = vi.fn();

vi.mock('../services/api', () => ({
  default: { get, defaults: { baseURL: '/api/v1' } },
  getApiErrorMessage: (_e: unknown, fallback: string) => fallback,
}));

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({ hosts: [], currentHost: null }),
}));

const features = new Set<string>();

vi.mock('../contexts/LicenseContext', () => ({
  useLicense: () => ({ hasFeature: (f: string) => features.has(f) }),
}));

const { Namespaces } = await import('./Namespaces');
const { NamespaceDetails } = await import('./NamespaceDetails');

describe('workloads licence gate', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    features.clear();
    get.mockResolvedValue({ data: { scopes: scopeSummaries, workloads: [] } });
  });

  it('shows the list when workloads is granted', async () => {
    features.add('workloads');
    render(
      <MemoryRouter>
        <Namespaces />
      </MemoryRouter>,
    );
    await waitFor(() => expect(screen.getByText('payments')).toBeInTheDocument());
    expect(get).toHaveBeenCalledWith('/scopes');
  });

  it('withholds the list and never calls the scope API without the entitlement', async () => {
    render(
      <MemoryRouter>
        <Namespaces />
      </MemoryRouter>,
    );
    expect(screen.getByText(/not included in this licence/i)).toBeInTheDocument();
    expect(screen.queryByText('payments')).not.toBeInTheDocument();
    expect(get).not.toHaveBeenCalled();
  });

  it('keeps the detail page from fetching a scope without the entitlement', () => {
    render(
      <MemoryRouter initialEntries={['/namespaces/view?key=k8s%2Fprod%2Fpayments']}>
        <NamespaceDetails />
      </MemoryRouter>,
    );
    expect(screen.getByText(/not included in this licence/i)).toBeInTheDocument();
    expect(get).not.toHaveBeenCalled();
  });
});
