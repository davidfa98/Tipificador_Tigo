import { useCallback, useEffect, useState } from 'react';
import { errorMessage, get } from '../api/client';
import type { Catalogs } from '../api/types';

/** Carga los catálogos activos desde la base de datos. */
export function useCatalogs() {
  const [catalogs, setCatalogs] = useState<Catalogs | null>(null);
  const [error, setError] = useState<string | null>(null);

  const reload = useCallback(async () => {
    try {
      const res = await get<{ catalogs: Catalogs }>('/api/catalogs');
      setCatalogs(res.catalogs);
      setError(null);
    } catch (e) {
      setError(errorMessage(e));
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  return { catalogs, error, reload };
}

/** Ejecuta fn cada intervalo mientras la pestaña esté visible, y al volver a ella. */
export function usePolling(fn: () => void, intervalMs: number, enabled = true) {
  useEffect(() => {
    if (!enabled) return;
    const tick = () => {
      if (document.visibilityState === 'visible') fn();
    };
    const timer = window.setInterval(tick, intervalMs);
    document.addEventListener('visibilitychange', tick);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', tick);
    };
  }, [fn, intervalMs, enabled]);
}
