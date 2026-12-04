import { createContext, useContext, useState, useEffect, useCallback, useRef, type ReactNode } from 'react';
import api from '../services/api';
import type { LicenseInfo } from '../types/license';

interface LicenseContextType {
  license: LicenseInfo | null;
  loading: boolean;
  refreshLicense: () => Promise<void>;
  activateLicense: (key: string) => Promise<LicenseInfo>;
  reactivateLicense: () => Promise<LicenseInfo>;
  deactivateLicense: () => Promise<void>;
  hasFeature: (feature: string) => boolean;
  isProOrAbove: boolean;
  isEnterprise: boolean;
}

const LicenseContext = createContext<LicenseContextType | undefined>(undefined);

const REFRESH_INTERVAL = 30 * 60 * 1000; // 30 minutes

export const LicenseProvider = ({ children }: { children: ReactNode }) => {
  const [license, setLicense] = useState<LicenseInfo | null>(null);
  const [loading, setLoading] = useState(true);
  // Generation guard: only the newest fetch may apply its response (poll vs. activate overlap)
  const fetchGenRef = useRef(0);

  const fetchLicense = useCallback(async () => {
    if (!localStorage.getItem('token')) {
      setLoading(false);
      return;
    }
    const gen = ++fetchGenRef.current;
    try {
      const { data } = await api.get('/license');
      if (gen !== fetchGenRef.current) return;
      setLicense(data);
    } catch (error) {
      console.error('Failed to fetch license info', error);
      if (gen !== fetchGenRef.current) return;
      // Keep the last-good license (e.g. a known Pro license) instead of fabricating a
      // community fallback over it. Only synthesize community when nothing was ever loaded,
      // so hasFeature() stays safe.
      setLicense(prev => prev
        ? { ...prev, error: 'Failed to fetch license info' }
        : {
            tier: 'community',
            valid: true,
            max_hosts: 1,
            current_hosts: 0,
            features: [],
            expiry: null,
            grace_period: false,
            grace_period_end: null,
            last_validated: new Date().toISOString(),
            error: 'Failed to fetch license info',
            license_key_masked: '',
          });
    } finally {
      if (gen === fetchGenRef.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    fetchLicense();
    const interval = setInterval(fetchLicense, REFRESH_INTERVAL);
    return () => clearInterval(interval);
  }, [fetchLicense]);

  const refreshLicense = useCallback(async () => {
    setLoading(true);
    await fetchLicense();
  }, [fetchLicense]);

  const activateLicense = useCallback(async (key: string): Promise<LicenseInfo> => {
    try {
      const { data } = await api.post('/license/activate', { license_key: key });
      // Supersede any in-flight poll so it can't overwrite the fresh activation result
      fetchGenRef.current++;
      setLicense(data);
      return data;
    } catch (error) {
      // A failed activation does not necessarily mean the tier changed. A seat
      // limit or an unreachable Licencia leaves the licence fully entitled, and
      // the backend sends that state in the error body precisely so the UI does
      // not show a Community tier the customer never lost.
      const carried = (error as { response?: { data?: { license?: LicenseInfo } } })?.response?.data?.license;
      if (carried) {
        fetchGenRef.current++;
        setLicense(carried);
      }
      throw error;
    }
  }, []);

  /**
   * Re-claims this machine's seat. Recovery for `SEAT_LIMIT_REACHED` after a
   * rebuild or reinstall, which otherwise reads as "your licence stopped
   * working" when the real cause is that the old install still holds the seat.
   */
  const reactivateLicense = useCallback(async (): Promise<LicenseInfo> => {
    const { data } = await api.post('/license/reactivate');
    fetchGenRef.current++;
    setLicense(data);
    return data;
  }, []);

  const deactivateLicense = useCallback(async () => {
    const { data } = await api.post('/license/deactivate');
    fetchGenRef.current++;
    setLicense(data);
  }, []);

  const hasFeature = useCallback((feature: string): boolean => {
    if (!license) return false;
    return license.features.includes(feature);
  }, [license]);

  const isProOrAbove = license?.tier === 'pro' || license?.tier === 'enterprise';
  const isEnterprise = license?.tier === 'enterprise';

  return (
    <LicenseContext.Provider value={{
      license,
      loading,
      refreshLicense,
      activateLicense,
      reactivateLicense,
      deactivateLicense,
      hasFeature,
      isProOrAbove,
      isEnterprise,
    }}>
      {children}
    </LicenseContext.Provider>
  );
};

export const useLicense = (): LicenseContextType => {
  const context = useContext(LicenseContext);
  if (!context) {
    throw new Error('useLicense must be used within a LicenseProvider');
  }
  return context;
};
