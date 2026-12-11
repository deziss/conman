import { describe, it, expect } from 'vitest';
import { getApiErrorMessage } from './api';

const failure = (data: unknown, message = 'Request failed with status code 400') =>
  Object.assign(new Error(message), { response: { status: 400, data } });

describe('getApiErrorMessage', () => {
  it('prefers the agent reason for an unsupported (501) response', () => {
    const err = Object.assign(failure({ error: 'not supported' }), {
      isUnsupported: true,
      unsupportedReason: 'nerdctl not installed',
    });
    expect(getApiErrorMessage(err, 'fallback')).toBe('nerdctl not installed');
  });

  it('uses the JSON error field', () => {
    expect(getApiErrorMessage(failure({ error: 'bad service' }), 'fallback')).toBe('bad service');
  });

  it('uses a plain-text body (agent http.Error) and trims the trailing newline', () => {
    expect(getApiErrorMessage(failure('replicas must be between 0 and 100\n'), 'fallback')).toBe(
      'replicas must be between 0 and 100',
    );
  });

  it('truncates a very long plain-text body', () => {
    const msg = getApiErrorMessage(failure('x'.repeat(1000)), 'fallback');
    expect(msg.length).toBeLessThan(1000);
    expect(msg.endsWith('...')).toBe(true);
  });

  it('ignores an HTML error page and falls back to the error message', () => {
    expect(getApiErrorMessage(failure('<html><body>502 Bad Gateway</body></html>'), 'fallback')).toBe(
      'Request failed with status code 400',
    );
  });

  it('ignores an empty plain-text body', () => {
    expect(getApiErrorMessage(failure('  \n'), 'fallback')).toBe('Request failed with status code 400');
  });

  it('falls back when there is no response and no message', () => {
    expect(getApiErrorMessage(undefined, 'fallback')).toBe('fallback');
    expect(getApiErrorMessage({}, 'fallback')).toBe('fallback');
  });
});
