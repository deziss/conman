/**
 * Formats bytes into a human-readable string (B, KB, MB, GB)
 */
export const formatFileSize = (bytes: number): string => {
    if (bytes === 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB'];
    const i = Math.floor(Math.log(bytes) / Math.log(1024));
    // Fixed precision: 0 decimal for bytes, 1 decimal for others
    return `${(bytes / Math.pow(1024, i)).toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
};

/**
 * Sentinel the API sends instead of a secret-looking config value
 * (e.g. a Slack webhook `url`, which embeds a bearer token in its path).
 * Defined here once; never weaken it - the API relies on the exact string
 * round-tripping untouched when a config is saved again.
 */
export const REDACTED_CONFIG_SENTINEL = '<redacted>';

/** Friendly replacement for REDACTED_CONFIG_SENTINEL in the UI. */
export const MASKED_CONFIG_LABEL = 'Hidden (secured)';

/** Tooltip shown on masked values. */
export const MASKED_CONFIG_HINT = 'Hidden for security: this value is a credential and is never sent to the browser.';

/** True only for the exact masked sentinel (never for look-alikes). */
export const isMaskedConfigValue = (value: unknown): boolean => value === REDACTED_CONFIG_SENTINEL;

/**
 * Display text for a config value coming back from the API. The masked
 * sentinel becomes a human-friendly label; every other string is returned
 * unchanged. Non-string input never throws - it is stringified, with
 * null/undefined rendered as an empty string.
 */
export const displayConfigValue = (value: unknown): string => {
    if (isMaskedConfigValue(value)) return MASKED_CONFIG_LABEL;
    if (typeof value === 'string') return value;
    if (value === null || value === undefined) return '';
    try {
        return String(value);
    } catch {
        // Hostile values (e.g. Object.create(null)) have no usable toString.
        return '';
    }
};

/**
 * Same replacement for strings that only *contain* the sentinel, e.g. a raw
 * JSON config blob shown as a last-resort fallback. Display-only: never feed
 * the result back into a request payload.
 */
export const maskMaskedConfigText = (text: unknown): string =>
    displayConfigValue(text).split(REDACTED_CONFIG_SENTINEL).join(MASKED_CONFIG_LABEL);
