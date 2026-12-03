// @vitest-environment node
import { describe, it, expect } from 'vitest';
import {
    formatFileSize,
    displayConfigValue,
    isMaskedConfigValue,
    maskMaskedConfigText,
    MASKED_CONFIG_LABEL,
    REDACTED_CONFIG_SENTINEL,
} from './format';

describe('formatFileSize', () => {
    it('formats 0 bytes correctly', () => {
        expect(formatFileSize(0)).toBe('0 B');
    });

    it('formats bytes correctly', () => {
        expect(formatFileSize(512)).toBe('512 B');
        expect(formatFileSize(1023)).toBe('1023 B');
    });

    it('formats kilobytes correctly', () => {
        expect(formatFileSize(1024)).toBe('1.0 KB');
        expect(formatFileSize(1536)).toBe('1.5 KB');
    });

    it('formats megabytes correctly', () => {
        expect(formatFileSize(1024 * 1024)).toBe('1.0 MB');
        expect(formatFileSize(2.5 * 1024 * 1024)).toBe('2.5 MB');
    });

    it('formats gigabytes correctly', () => {
        expect(formatFileSize(1024 * 1024 * 1024)).toBe('1.0 GB');
        expect(formatFileSize(10.2 * 1024 * 1024 * 1024)).toBe('10.2 GB');
    });
});

describe('isMaskedConfigValue', () => {
    it('matches the exact sentinel the API sends for secrets', () => {
        expect(isMaskedConfigValue(REDACTED_CONFIG_SENTINEL)).toBe(true);
    });

    it.each([
        { value: '', label: 'empty string' },
        { value: '<redacted ', label: 'sentinel with trailing whitespace' },
        { value: '<REDACTED>', label: 'upper-case look-alike' },
        { value: '<<redacted>>', label: 'wrapped sentinel' },
        { value: 'https://hooks.slack.com/services/T000/B000/XXX', label: 'real webhook URL' },
        { value: null, label: 'null' },
        { value: undefined, label: 'undefined' },
        { value: 0, label: 'zero' },
        { value: false, label: 'false' },
    ])('does not match the sentinel for $label', ({ value }) => {
        expect(isMaskedConfigValue(value)).toBe(false);
    });
});

describe('displayConfigValue', () => {
    it('replaces the masked sentinel with friendly text', () => {
        expect(displayConfigValue('<redacted>')).toBe(MASKED_CONFIG_LABEL);
        expect(displayConfigValue('<redacted>')).not.toContain('redacted');
    });

    it.each([
        'https://hooks.slack.com/services/T00000000/B00000000/SHORT',
        'http://localhost:3000',
        '+15555550123',
        'ops@example.com',
        'whatsapp',
        '',
        '   ',
        '<redacted',
        'not-a-secret',
    ])('returns %s untouched', (input) => {
        expect(displayConfigValue(input)).toBe(input);
    });

    it.each([
        [null, ''],
        [undefined, ''],
        [42, '42'],
        [0, '0'],
        [true, 'true'],
        [false, 'false'],
    ])('stringifies %s (%s) without throwing', (input, expected) => {
        expect(displayConfigValue(input)).toBe(expected);
    });

    it('never throws for objects and arrays', () => {
        expect(() => displayConfigValue({ a: 1 })).not.toThrow();
        expect(() => displayConfigValue([1, 2])).not.toThrow();
        expect(() => displayConfigValue(Symbol('x'))).not.toThrow();
        expect(typeof displayConfigValue({ a: 1 })).toBe('string');
        expect(displayConfigValue([1, 2])).toBe('1,2');
    });

    it('is safe with hostile prototype-less objects', () => {
        expect(() => displayConfigValue(Object.create(null))).not.toThrow();
    });
});

describe('maskMaskedConfigText', () => {
    it('replaces sentinels embedded in a raw config blob', () => {
        expect(maskMaskedConfigText('{"url":"<redacted>","level":"warn"}'))
            .toBe(`{"url":"${MASKED_CONFIG_LABEL}","level":"warn"}`);
    });

    it('replaces every occurrence', () => {
        expect(maskMaskedConfigText('<redacted> and <redacted>'))
            .toBe(`${MASKED_CONFIG_LABEL} and ${MASKED_CONFIG_LABEL}`);
    });

    it('leaves non-sentinel text untouched', () => {
        expect(maskMaskedConfigText('{"url":"https://hooks.slack.com/services/x"}'))
            .toBe('{"url":"https://hooks.slack.com/services/x"}');
    });

    it('never re-introduces the sentinel', () => {
        expect(maskMaskedConfigText('<redacted>')).not.toContain(REDACTED_CONFIG_SENTINEL);
    });
});
