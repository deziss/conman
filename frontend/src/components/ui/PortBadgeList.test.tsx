import { render, screen, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';
import type { FormattedPort } from '../../utils/ports';

// Port URLs are derived from agent-supplied host data, so they are untrusted.
// Stubbing the parser is how the component's own href guard gets exercised.
let parsedPorts: FormattedPort[] = [];

vi.mock('../../utils/ports', async () => {
    const actual = await vi.importActual<typeof import('../../utils/ports')>('../../utils/ports');
    return {
        ...actual,
        parseContainerPorts: () => parsedPorts,
    };
});

const { PortBadgeList } = await import('./PortBadgeList');

const mappedPort = (url: string): FormattedPort => ({
    publicPort: 8080,
    privatePort: 80,
    type: 'tcp',
    display: '8080:80',
    url,
});

// The ports modal renders through a portal, so it lands on document.body rather
// than inside the render container.
const allAnchors = () => Array.from(document.querySelectorAll('a[href]'));

describe('PortBadgeList href safety', () => {
    beforeEach(() => {
        parsedPorts = [];
    });

    it('renders a normal http URL as a clickable link', () => {
        parsedPorts = [mappedPort('http://10.0.0.5:8080')];
        render(<PortBadgeList ports={parsedPorts} />);

        const link = screen.getByRole('link', { name: /8080:80/ });
        expect(link).toHaveAttribute('href', 'http://10.0.0.5:8080');
        expect(link).toHaveAttribute('rel', 'noopener noreferrer');
        expect(link).toHaveAttribute('title', 'Open http://10.0.0.5:8080');
    });

    it.each([
        'javascript:alert(1)',
        'JavaScript:alert(1)',
        'data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==',
        'vbscript:msgbox(1)',
    ])('renders no clickable href for the hostile value %s', (url) => {
        parsedPorts = [mappedPort(url)];
        const { container } = render(<PortBadgeList ports={parsedPorts} />);

        expect(allAnchors()).toHaveLength(0);
        expect(container.querySelector('a')).toBeNull();
        expect(container.innerHTML).not.toContain('alert');
        // The port is still shown, just as the plain non-clickable badge.
        expect(screen.getByText('8080:80')).toBeInTheDocument();
    });

    it('renders no "Open" link inside the ports modal for a hostile URL', () => {
        parsedPorts = [mappedPort('javascript:alert(document.domain)')];
        render(<PortBadgeList ports={parsedPorts} maxVisible={0} />);

        fireEvent.click(screen.getByRole('button', { name: /more/i }));

        expect(screen.queryByText('Open')).not.toBeInTheDocument();
        expect(allAnchors()).toHaveLength(0);
        expect(screen.getAllByText('8080:80').length).toBeGreaterThan(0);
    });

    it.each([
        'http://10.0.0.5:8080',
        'https://host1.example.com:8080',
    ])('keeps the "Open" link inside the ports modal for %s', (url) => {
        parsedPorts = [mappedPort(url)];
        render(<PortBadgeList ports={parsedPorts} maxVisible={0} />);

        fireEvent.click(screen.getByRole('button', { name: /more/i }));

        const link = screen.getByRole('link', { name: /Open/ });
        expect(link).toHaveAttribute('href', url);
    });
});

// The ports overlay is hand-rolled (a portal, not Headless UI's <Dialog>), so
// none of its dialog semantics are free. These pin the parts that were missing:
// without them a screen-reader user is moved into an unlabelled box they cannot
// leave, and Escape is the only exit nobody mentions.
describe('PortBadgeList ports modal accessibility', () => {
    beforeEach(() => {
        parsedPorts = [mappedPort('http://10.0.0.5:8080')];
        document.body.style.overflow = '';
    });

    const openModal = () => {
        render(<PortBadgeList ports={parsedPorts} maxVisible={0} />);
        fireEvent.click(screen.getByRole('button', { name: /more/i }));
    };

    it('is a named modal dialog', () => {
        openModal();
        const dialog = screen.getByRole('dialog');
        expect(dialog).toHaveAttribute('aria-modal', 'true');
        // Named from the heading, so the announcement says what the box is
        // rather than just "dialog".
        expect(dialog).toHaveAccessibleName(/All Exposed Ports/);
    });

    it('moves focus inside the dialog on open', () => {
        openModal();
        const dialog = screen.getByRole('dialog');
        expect(dialog.contains(document.activeElement)).toBe(true);
    });

    it('Escape closes it and restores background scrolling', () => {
        openModal();
        expect(screen.getByRole('dialog')).toBeInTheDocument();
        // The hook locks the background; if this were false the lock never ran.
        expect(document.body.style.overflow).toBe('hidden');

        fireEvent.keyDown(document.documentElement, { key: 'Escape' });

        expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
        expect(document.body.style.overflow).toBe('');
    });
});
