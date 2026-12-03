/**
 * Returns the URL only if it parses and uses the http: or https: protocol.
 * Use for any href built from untrusted data (image metadata, scan reports, etc.)
 * so javascript:/data:/file: URLs never reach the DOM.
 */
export const safeExternalUrl = (url: string): string | undefined => {
    try {
        const parsed = new URL(url);
        if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
            return url;
        }
        return undefined;
    } catch {
        return undefined;
    }
};
