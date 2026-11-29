import { useCallback, useEffect, useRef, useState } from 'react';

export type Resource<T> = {
  data: T | undefined;
  error: unknown;
  loading: boolean;
  // True when data is from an earlier read and the latest refresh failed.
  stale: boolean;
  reload: () => Promise<void>;
};

// Loads a read once per key change and on demand. Earlier data is kept (and
// marked stale) when a refresh fails.
export function useResource<T>(load: ((signal: AbortSignal) => Promise<T>) | null, deps: unknown[]): Resource<T> {
  const [data, setData] = useState<T>();
  const [error, setError] = useState<unknown>();
  const [loading, setLoading] = useState(false);
  const loader = useRef(load);
  loader.current = load;
  const controller = useRef<AbortController | null>(null);

  const reload = useCallback(async () => {
    const current = loader.current;
    controller.current?.abort();
    if (!current) return;
    const abort = new AbortController();
    controller.current = abort;
    setLoading(true);
    try {
      const value = await current(abort.signal);
      if (abort.signal.aborted) return;
      setData(value);
      setError(undefined);
    } catch (failure) {
      if (abort.signal.aborted) return;
      setError(failure);
    } finally {
      if (!abort.signal.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    setData(undefined);
    setError(undefined);
    void reload();
    return () => controller.current?.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps);

  return { data, error, loading, stale: Boolean(error) && data !== undefined, reload };
}
