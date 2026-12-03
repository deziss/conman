/**
 * A request the caller is not allowed to complete looks exactly like "there is
 * no data" to a component that only tracks `loading` + `rows`, which is how a
 * `403` ends up rendering an empty table that claims nothing happened. Map the
 * axios error to an explicit access state so callers can say "restricted"
 * instead of "empty", and stop polling a forbidden endpoint.
 */
export type AccessState = 'ok' | 'unauthorized' | 'forbidden' | 'license' | 'error';

/** Shape of the errors `services/api.ts` rejects with (AxiosError + its tags). */
interface HttpErrorLike {
    response?: { status?: number; data?: unknown } | null;
    isLicenseError?: boolean;
}

const hasLicenseFlag = (err: HttpErrorLike): boolean => {
    if (err.isLicenseError === true) return true;
    const data = err.response?.data as { license_required?: unknown } | null | undefined;
    return Boolean(data && data.license_required);
};

/**
 * Classifies a failed request. `'ok'` is never returned here — callers set it
 * themselves on a successful response. Anything that is not an HTTP 401/403
 * stays `'error'` so genuine outages keep their existing behaviour.
 */
export const resolveAccessState = (error: unknown): AccessState => {
    const err = (error ?? {}) as HttpErrorLike;
    const status = err.response?.status;
    if (status === 403) return hasLicenseFlag(err) ? 'license' : 'forbidden';
    if (status === 401) return 'unauthorized';
    return 'error';
};

/** True when retrying without a permission/license change is pointless. */
export const isAccessBlocked = (state: AccessState): boolean =>
    state === 'unauthorized' || state === 'forbidden' || state === 'license';

export interface AccessNotice {
    title: string;
    detail: string;
}

/** Calm copy for the blocked states; `null` means "render normally". */
export const accessNotice = (state: AccessState): AccessNotice | null => {
    switch (state) {
        case 'forbidden':
            return {
                title: 'The audit trail is restricted to administrators',
                detail: 'Your role does not include the activities:read permission, so no events are shown. Ask an administrator if you need access to this history.',
            };
        case 'license':
            return {
                title: 'The audit trail is not included in your plan',
                detail: 'Recording and reading system activity requires a license with the audit_logs feature.',
            };
        case 'unauthorized':
            return {
                title: 'Sign in to view the audit trail',
                detail: 'Your session is no longer valid, so the activity history could not be loaded.',
            };
        default:
            return null;
    }
};
