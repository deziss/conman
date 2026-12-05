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
    // License-gated feature: tag the error so UI can show upgrade prompt
    if (error.response?.status === 403 && error.response?.data?.license_required) {
      error.isLicenseError = true;
      error.requiredFeature = error.response.data.feature;
    }
    return Promise.reject(error);
  }
);

export default api;