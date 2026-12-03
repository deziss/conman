import { describe, expect, it } from 'vitest';
import {
    buildStackUpdatePayload,
    isEnvAvailable,
    mergeStackEnvironment,
    type Stack
} from './stackEnv';

const baseStack: Stack = {
    ID: 1,
    Name: 'demo',
    Status: 'active',
    Message: '',
    ComposeContent: 'services: {}',
    EnvContent: 'SECRET=old',
    CreatedAt: '2026-01-01T00:00:00Z',
    containers: []
};

// Contract: `null` (or any non-string) means the environment could NOT be read
// (403 for missing stacks_secrets:read, or a failed request). That is NOT the
// same as `''`, which means the real .env was loaded and is genuinely empty.
describe('isEnvAvailable', () => {
    it('treats a loaded string — even an empty one — as available', () => {
        expect(isEnvAvailable('')).toBe(true);
        expect(isEnvAvailable('SECRET=new')).toBe(true);
    });

    it('treats null/undefined as unavailable', () => {
        expect(isEnvAvailable(null)).toBe(false);
        expect(isEnvAvailable(undefined as unknown as null)).toBe(false);
    });
});

describe('mergeStackEnvironment', () => {
    it('uses the dedicated environment response', () => {
        const merged = mergeStackEnvironment(baseStack, 'SECRET=new');
        expect(merged.EnvContent).toBe('SECRET=new');
    });

    it('preserves an explicitly empty environment', () => {
        const merged = mergeStackEnvironment(baseStack, '');
        expect(merged.EnvContent).toBe('');
    });

    it('renders blank when unavailable without claiming the env is empty', () => {
        const merged = mergeStackEnvironment(baseStack, null);
        // Blank for display only; availability, never emptiness, gates writes.
        expect(merged.EnvContent).toBe('');
        expect(isEnvAvailable(null)).toBe(false);
    });

    it('does not leak the stack row value into the editor', () => {
        expect(mergeStackEnvironment(baseStack, null).EnvContent).not.toBe(baseStack.EnvContent);
    });
});

describe('buildStackUpdatePayload', () => {
    it('includes env_content when the environment was loaded', () => {
        const payload = buildStackUpdatePayload({
            name: 'demo',
            composeContent: 'services: {}',
            envText: 'SECRET=new',
            envAvailable: true
        });
        expect(payload).toEqual({
            name: 'demo',
            compose_content: 'services: {}',
            env_content: 'SECRET=new'
        });
    });

    it('still sends env_content when the loaded environment is genuinely empty', () => {
        const payload = buildStackUpdatePayload({
            name: 'demo',
            composeContent: 'services: {}',
            envText: '',
            envAvailable: true
        });
        expect('env_content' in payload).toBe(true);
        expect(payload.env_content).toBe('');
    });

    it('omits the env_content key entirely when the environment is unavailable', () => {
        const payload = buildStackUpdatePayload({
            name: 'demo',
            composeContent: 'services: {}',
            envText: '',
            envAvailable: false
        });
        // The key must be absent, not merely undefined: the backend redeploys and
        // truncates the real .env for any non-nil env_content.
        expect(Object.prototype.hasOwnProperty.call(payload, 'env_content')).toBe(false);
        expect(JSON.parse(JSON.stringify(payload))).toEqual({
            name: 'demo',
            compose_content: 'services: {}'
        });
    });

    it('still saves the other fields when the environment is unavailable', () => {
        const payload = buildStackUpdatePayload({
            name: 'demo',
            composeContent: 'services:\n  web: {}',
            envText: 'IGNORED',
            envAvailable: false
        });
        expect(payload.compose_content).toBe('services:\n  web: {}');
        expect(payload.name).toBe('demo');
        expect(payload.env_content).toBeUndefined();
    });
});
