import { describe, it, expect } from 'vitest';
import { safeExternalUrl } from './url';

describe('safeExternalUrl', () => {
    it.each([
        ['javascript:alert(1)', 'lowercase javascript'],
        ['JavaScript:alert(1)', 'mixed-case javascript'],
        ['  javascript:alert(1)  ', 'javascript with surrounding whitespace'],
        ['javascript\t:alert(1)', 'javascript with an embedded tab'],
        ['data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==', 'data URL'],
        ['data:text/html,<script>alert(1)</script>', 'inline data URL'],
        ['vbscript:msgbox(1)', 'vbscript'],
        ['VBScript:msgbox(1)', 'mixed-case vbscript'],
        ['file:///etc/passwd', 'local file'],
        ['blob:https://example.com/1f2e3d4c', 'blob URL'],
        ['about:blank', 'about URL'],
        ['view-source:https://example.com', 'view-source'],
        ['javascript&colon;alert(1)', 'HTML entity colon'],
    ])('rejects %s (%#)', (input) => {
        expect(safeExternalUrl(input)).toBeUndefined();
    });

    it.each([
        ['/containers', 'root-relative path'],
        ['containers', 'bare relative path'],
        ['//evil.test/x.js', 'protocol-relative URL'],
        ['', 'empty string'],
        ['   ', 'whitespace only'],
        ['not a url at all', 'plain text'],
        ['\\evil.test\\share', 'unc-style path'],
    ])('rejects %s (%#)', (input) => {
        expect(safeExternalUrl(input)).toBeUndefined();
    });

    it.each([
        'http://localhost:8080',
        'https://example.com/docs?utm_source=conman#top',
        'http://10.0.0.5:9000/api/health',
        'https://example.com/a/b/c',
    ])('returns %s untouched', (input) => {
        expect(safeExternalUrl(input)).toBe(input);
    });

    it('is case-insensitive about the accepted schemes', () => {
        expect(safeExternalUrl('HTTP://Example.COM')).toBe('HTTP://Example.COM');
        expect(safeExternalUrl('HTTPS://Example.COM')).toBe('HTTPS://Example.COM');
    });
});
