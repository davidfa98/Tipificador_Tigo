import { useSyncExternalStore } from 'react';

// Marca de la aplicación. El logo se resuelve en este orden:
//   1. window.__APP_CONFIG__.logoUrl  (inyectado en tiempo de ejecución)
//   2. VITE_LOGO_URL                  (configurado al compilar)
//   3. /logo.png                      (activo estático en public/)
// Se descarga una sola vez y se conserva en memoria como object URL, de modo que
// el login, el encabezado y las vistas reutilizan la misma copia sin parpadeos.

export const APP_NAME =
  window.__APP_CONFIG__?.appName || import.meta.env.VITE_APP_NAME || 'Gestión de Cancelaciones';

const configuredUrl = window.__APP_CONFIG__?.logoUrl || import.meta.env.VITE_LOGO_URL || '/logo.png';

let current = configuredUrl;
const listeners = new Set<() => void>();

function publish(url: string) {
  current = url;
  listeners.forEach((l) => l());
}

/** Inyecta un logo en memoria (URL, data URI o Blob) sin recompilar. */
export function setLogo(source: string | Blob) {
  publish(typeof source === 'string' ? source : URL.createObjectURL(source));
}

async function preload() {
  if (configuredUrl.startsWith('data:') || configuredUrl.startsWith('blob:')) return;
  try {
    const res = await fetch(configuredUrl, { cache: 'force-cache' });
    if (!res.ok) return;
    const blob = await res.blob();
    if (blob.type.startsWith('image/')) publish(URL.createObjectURL(blob));
  } catch {
    // Si falla la precarga se sigue usando la URL configurada.
  }
}
void preload();

export function useLogoUrl(): string {
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
    () => current,
  );
}
