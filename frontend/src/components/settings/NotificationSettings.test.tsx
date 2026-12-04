import { render, screen, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

// The component only ever fetches, creates, tests and deletes channels, so the
// mocked api object also lets us assert nothing is ever PUT with display text.
const get = vi.fn();
const post = vi.fn();
const put = vi.fn();
const del = vi.fn();

vi.mock('../../services/api', () => ({
    default: { get, post, put, delete: del },
}));

vi.mock('react-hot-toast', () => ({
    default: { success: vi.fn(), error: vi.fn() },
}));

// The component reads the com0_alerts entitlement so it can avoid offering a
// channel type the server would reject. Tests exercise webhook behaviour, so a
// fully entitled licence keeps the existing expectations intact.
vi.mock('../../contexts/LicenseContext', () => ({
    useLicense: () => ({ hasFeature: () => true }),
}));

const { NotificationSettings } = await import('./NotificationSettings');

const channelsPayload = [
    { ID: 1, Name: '#devops-alerts', Type: 'webhook', Config: JSON.stringify({ url: '<redacted>' }) },
    {
        ID: 2, Name: 'WhatsApp Ops', Type: 'com0',
        Config: JSON.stringify({ endpoint: '<redacted>', channel: 'whatsapp', to: '+15555550123', api_key: '<redacted>' }),
    },
    { ID: 3, Name: 'Plain', Type: 'webhook', Config: JSON.stringify({ url: 'https://hooks.example.com/x' }) },
];

describe('NotificationSettings channel list', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        get.mockImplementation((url: string) =>
            Promise.resolve({ data: url.endsWith('/channels') ? channelsPayload : [] }));
        post.mockResolvedValue({ data: {} });
        put.mockResolvedValue({ data: {} });
        del.mockResolvedValue({ data: {} });
    });

    it('renders friendly text instead of the raw <redacted> sentinel', async () => {
        const { container } = render(<NotificationSettings />);
        await waitFor(() => expect(screen.getByText('#devops-alerts')).toBeInTheDocument());

        expect(container.textContent).not.toContain('<redacted>');
        expect(screen.getAllByText(/Hidden \(secured\)/).length).toBeGreaterThanOrEqual(2);
        expect(screen.getByText('Hidden (secured)')).toBeInTheDocument();
    });

    it('explains the masked value in a tooltip', async () => {
        render(<NotificationSettings />);
        await waitFor(() => expect(screen.getByText('WhatsApp Ops')).toBeInTheDocument());

        expect(screen.getByText('Hidden (secured)').getAttribute('title')).toMatch(/security/i);
        expect(
            screen.getByText('Com0 [WHATSAPP]: +15555550123 via Hidden (secured)').getAttribute('title')
        ).toMatch(/security/i);
    });

    it('keeps non-secret config values visible and un-tooltipped as security text', async () => {
        render(<NotificationSettings />);
        await waitFor(() => expect(screen.getByText('Plain')).toBeInTheDocument());

        const visible = screen.getByText('https://hooks.example.com/x');
        expect(visible).toBeInTheDocument();
        expect(visible.getAttribute('title')).toBe('https://hooks.example.com/x');
    });

    it('shows the com0 recipient while masking its endpoint', async () => {
        render(<NotificationSettings />);
        await waitFor(() => expect(screen.getByText('WhatsApp Ops')).toBeInTheDocument());

        expect(screen.getByText('Com0 [WHATSAPP]: +15555550123 via Hidden (secured)')).toBeInTheDocument();
    });

    it('never sends display text to the API', async () => {
        render(<NotificationSettings />);
        await waitFor(() => expect(screen.getByText('WhatsApp Ops')).toBeInTheDocument());

        expect(put).not.toHaveBeenCalled();
        expect(post).not.toHaveBeenCalled();
        expect(JSON.stringify([get.mock.calls, post.mock.calls, put.mock.calls])).not.toContain('Hidden (secured)');
    });
});
