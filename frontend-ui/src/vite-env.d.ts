/// <reference types="vite/client" />

interface ImportMetaEnv {
  readonly VITE_LOGO_URL?: string;
  readonly VITE_APP_NAME?: string;
}

interface Window {
  /** Configuración opcional inyectada en tiempo de ejecución (antes de cargar la app). */
  __APP_CONFIG__?: { logoUrl?: string; appName?: string };
}
