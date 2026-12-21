/// <reference types="vite/client" />

interface ImportMetaEnv {
  readonly VITE_LOGO_URL?: string;
  readonly VITE_APP_NAME?: string;
  // Datos del responsable del tratamiento para las páginas legales (src/legal/config.ts).
  readonly VITE_LEGAL_RAZON_SOCIAL?: string;
  readonly VITE_LEGAL_NIT?: string;
  readonly VITE_LEGAL_DOMICILIO?: string;
  readonly VITE_LEGAL_DIRECCION?: string;
  readonly VITE_LEGAL_CORREO?: string;
  readonly VITE_LEGAL_TELEFONO?: string;
  readonly VITE_LEGAL_AREA?: string;
  readonly VITE_LEGAL_VIGENCIA?: string;
  readonly VITE_LEGAL_POLITICA_URL?: string;
}

interface Window {
  /** Configuración opcional inyectada en tiempo de ejecución (antes de cargar la app). */
  __APP_CONFIG__?: {
    logoUrl?: string;
    appName?: string;
    legal?: Partial<{
      razonSocial: string;
      nit: string;
      domicilio: string;
      direccion: string;
      correo: string;
      telefono: string;
      area: string;
      vigencia: string;
      politicaUrl: string;
    }>;
  };
}
