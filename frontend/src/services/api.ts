import axios from 'axios';

const api = axios.create({
  baseURL: '/api/v1',
  timeout: 30000,
  headers: {
    'Content-Type': 'application/json',
  },
});

/**
 * Budget for stack import/export/push calls, which run server-side for minutes
 * (git clone, archive extraction). The default 30s would abort them in the
 * browser before the control plane's own budget is reached.
 *
 * The chain is deliberate and must stay ordered, or whichever layer is
 * shortest decides when the operation fails:
 *   browser 180s > control plane listener 165s > proxy 150s > agent git 120s
 * See backend/internal/api/agent_proxy.go and backend/cmd/server/main.go.
 */
export const STACK_OP_TIMEOUT = 180000;

api.interceptors.request.use((config) => {
  const token = localStorage.getItem('token');
  if (token) {
    config.headers.Authorization = `Bearer ${token}`;
  }
  return config;
});

api.interceptors.response.use(
  (response) => response,
  (error) => {
    if (error.response?.status === 401) {
      localStorage.removeItem('token');
      if (window.location.pathname !== '/login') {
        window.location.href = '/login';
      }
    }
    // Agent says this runtime cannot do the action (HTTP 501 with {error, capability, reason}).
    // Tag it so the UI shows the reason instead of a generic failure.
    if (error.response?.status === 501) {
      const data = error.response.data || {};
      error.isUnsupported = true;
      error.capability = data.capability;
      error.unsupportedReason = data.reason || data.error || "Not supported by this host's runtime";
    }
    // License-gated feature: tag the error so UI can show upgrade prompt
    if (error.response?.status === 403 && error.response?.data?.license_required) {
      error.isLicenseError = true;
      error.requiredFeature = error.response.data.feature;
    }
    return Promise.reject(error);
  }
);

/** Longest plain-text response body shown to the user as an error message. */
const MAX_PLAIN_ERROR_LENGTH = 300;

/**
 * Message from a plain-text error body. The agent answers several validation
 * failures with http.Error (text/plain, not JSON), which axios leaves as a string
 * in response.data. HTML (a proxy's error page) is not a message, so it is skipped.
 */
const plainTextError = (body: string): string | undefined => {
  const text = body.trim();
  if (text === '' || text.startsWith('<')) return undefined;
  return text.length > MAX_PLAIN_ERROR_LENGTH ? `${text.slice(0, MAX_PLAIN_ERROR_LENGTH)}...` : text;
};

/**
 * Human-readable message for a failed request, preferring the agent's reason for 501s,
 * then the JSON `error` field, then a plain-text body.
 */
export const getApiErrorMessage = (err: unknown, fallback: string): string => {
  const e = err as
    | {
        isUnsupported?: boolean;
        unsupportedReason?: string;
        response?: { data?: { error?: string } | string };
        message?: string;
      }
    | undefined;
  if (e?.isUnsupported && e.unsupportedReason) return e.unsupportedReason;
  const data = e?.response?.data;
  const fromBody = typeof data === 'string' ? plainTextError(data) : data?.error;
  return fromBody || e?.message || fallback;
};

export default api;