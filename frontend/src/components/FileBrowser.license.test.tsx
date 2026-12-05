import { render, screen, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

// The Download button in the container file browser is a paid capability
// (`file_download`): the proxied download route refuses without the
// entitlement, so Community must not render the button at all. Uploading is
// deliberately NOT entitlement-gated, so it must stay visible on every plan.

const get = vi.fn();
const post = vi.fn();

vi.mock('../services/api', () => ({
    default: { get, post, defaults: { baseURL: '/api/v1' } },
}));

vi.mock('react-hot-toast', () => ({
    default: { success: vi.fn(), error: vi.fn() },
}));

vi.mock('../contexts/HostContext', () => ({
    useHost: () => ({ currentHost: { id: 'host-1' } }),
}));

// Mutable so a single import of FileBrowser can be exercised under both plans.
const features = new Set<string>();

vi.mock('../contexts/LicenseContext', () => ({
    useLicense: () => ({ hasFeature: (f: string) => features.has(f) }),
}));

const { FileBrowser } = await import('./FileBrowser');

const fileList = [
    { name: 'app.log', size: 12, mode: '-rw-r--r--', mod_time: '2025-01-01', is_dir: false },
    { name: 'conf.d', size: 0, mode: 'drwxr-xr-x', mod_time: '2025-01-01', is_dir: true },
];

describe('FileBrowser download entitlement', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        features.clear();
        get.mockResolvedValue({ data: fileList });
    });

    it('hides the Download button on a plan without file_download', async () => {
        render(<FileBrowser containerId="c1" />);
        await waitFor(() => expect(screen.getByText('app.log')).toBeInTheDocument());

        expect(screen.queryByText('Download')).not.toBeInTheDocument();
        // Browsing and uploading are not gated, they must survive.
        expect(screen.getByText('Upload')).toBeInTheDocument();
        expect(screen.getByText('conf.d')).toBeInTheDocument();
    });

    it('shows the Download button once the plan grants file_download', async () => {
        features.add('file_download');
        render(<FileBrowser containerId="c1" />);
        await waitFor(() => expect(screen.getByText('Download')).toBeInTheDocument());
    });
});
