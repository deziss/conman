import { useEffect, useState } from 'react';

/** Loads one report and tracks loading/error. `key` must change when the request changes. */
export function useReportData<T>(load: () => Promise<T>, key: string) {
  const [state, setState] = useState<{ data: T | null; error: string | null; loading: boolean }>({
    data: null,
    error: null,
    loading: true,
  });

  useEffect(() => {
    let cancelled = false;
    setState(s => ({ ...s, loading: true, error: null }));
    load()
      .then(data => { if (!cancelled) setState({ data, error: null, loading: false }); })
      .catch(err => {
        if (cancelled) return;
        const msg = err?.response?.data?.error || err?.message || 'Could not load this report.';
        setState({ data: null, error: String(msg), loading: false });
      });
    return () => { cancelled = true; };
    // `load` is rebuilt every render; the caller's `key` captures what it reads.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);

  return state;
}
