import { useCallback, useEffect, useRef, useState } from 'react';
import { errorMessage, getRevalidated, peekRevalidated } from '../api/client';
import type { Catalogs } from '../api/types';

const CATALOGS_PATH = '/api/catalogs';

/**
 * Carga los catálogos activos desde la base de datos.
 *
 * Si ya se cargaron en esta sesión (al pasar por otra pantalla), la pantalla
 * arranca con ellos y no espera la respuesta para pintar sus listas ni para
 * pedir sus datos. Igual se le pregunta al servidor si cambiaron: si cambiaron
 * llegan los nuevos, y si no, no se vuelve a pintar nada.
 */
export function useCatalogs() {
  const [catalogs, setCatalogs] = useState<Catalogs | null>(
    () => peekRevalidated<{ catalogs: Catalogs }>(CATALOGS_PATH)?.catalogs ?? null,
  );
  const [error, setError] = useState<string | null>(null);

  const reload = useCallback(async () => {
    try {
      const res = await getRevalidated<{ catalogs: Catalogs }>(CATALOGS_PATH);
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

/**
 * Carga una lectura que se refresca sola. Devuelve la función que la pide:
 *
 *  - Solo se aplica la respuesta de la última petición: una que llega tarde
 *    no pisa datos más nuevos (por ejemplo, la cola después de tomar una
 *    solicitud).
 *  - Con { poll: true } no lanza otra petición si la anterior no ha vuelto:
 *    con la red lenta, el refresco automático no acumula peticiones.
 *  - Lo que no cambió no se descarga ni se vuelve a pintar (getRevalidated).
 */
export function useLatest<T>(path: string, apply: (data: T) => void, onError?: (e: unknown) => void) {
  const seq = useRef(0);
  const pending = useRef(0);
  const handlers = useRef({ apply, onError });
  handlers.current = { apply, onError };
  // Al cambiar de consulta (otro rango, otro filtro) lo anterior ya no cuenta.
  useEffect(() => () => { seq.current += 1; }, [path]);
  return useCallback(
    (opts?: { poll?: boolean }) => {
      if (opts?.poll && pending.current > 0) return Promise.resolve();
      const mine = ++seq.current;
      pending.current += 1;
      return getRevalidated<T>(path)
        .then((data) => {
          if (mine === seq.current) handlers.current.apply(data);
        })
        .catch((e) => {
          if (mine === seq.current) handlers.current.onError?.(e);
        })
        .finally(() => {
          pending.current -= 1;
        });
    },
    [path],
  );
}
