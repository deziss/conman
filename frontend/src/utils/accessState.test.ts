// Pure logic: no DOM needed, and the node environment keeps this fast.
// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { accessNotice, isAccessBlocked, resolveAccessState } from './accessState';

// A 403 from the new `activities:read` Casbin check must not look like "no records".
describe('resolveAccessState', () => {
    it('maps a plain 403 to forbidden', () => {
        expect(resolveAccessState({ response: { status: 403, data: { error: 'forbidden' } } }))
            .toBe('forbidden');
    });

    it('maps a 403 without a response body to forbidden', () => {
        expect(resolveAccessState({ response: { status: 403 } })).toBe('forbidden');
    });

    it('maps the pre-existing license 403 to license, via body or interceptor tag', () => {
        expect(resolveAccessState({
            response: { status: 403, data: { license_required: true, feature: 'audit_logs' } },
        })).toBe('license');
        expect(resolveAccessState({ response: { status: 403, data: {} }, isLicenseError: true }))
            .toBe('license');
    });

    it('does not treat a falsy license_required as a license error', () => {
        expect(resolveAccessState({ response: { status: 403, data: { license_required: false } } }))
            .toBe('forbidden');
    });

    it('maps 401 to unauthorized', () => {
        expect(resolveAccessState({ response: { status: 401 } })).toBe('unauthorized');
    });

    it.each([500, 404, 429, undefined])('leaves status %s as a generic error', (status) => {
        expect(resolveAccessState({ response: { status } })).toBe('error');
    });

    it('treats network failures and non-error throws as generic errors', () => {
        expect(resolveAccessState(new Error('Network Error'))).toBe('error');
        expect(resolveAccessState(undefined)).toBe('error');
        expect(resolveAccessState(null)).toBe('error');
        expect(resolveAccessState('boom')).toBe('error');
    });
});

describe('isAccessBlocked', () => {
    it('blocks polling for every denied state only', () => {
        expect(isAccessBlocked('forbidden')).toBe(true);
        expect(isAccessBlocked('license')).toBe(true);
        expect(isAccessBlocked('unauthorized')).toBe(true);
        expect(isAccessBlocked('ok')).toBe(false);
        expect(isAccessBlocked('error')).toBe(false);
    });
});

describe('accessNotice', () => {
    it('renders normally for ok and generic failures', () => {
        expect(accessNotice('ok')).toBeNull();
        expect(accessNotice('error')).toBeNull();
    });

    it('does not claim the audit trail is empty when it is restricted', () => {
        const notice = accessNotice('forbidden');
        expect(notice?.title).toBe('The audit trail is restricted to administrators');
        expect(notice?.detail).not.toMatch(/no activity records/i);
    });

    it('gives the license case its own copy', () => {
        const notice = accessNotice('license');
        expect(notice?.detail).toContain('audit_logs');
        expect(notice?.title).not.toBe(accessNotice('forbidden')?.title);
    });

    it('has copy for the expired-session case', () => {
        expect(accessNotice('unauthorized')?.title).toBeTruthy();
    });
});
