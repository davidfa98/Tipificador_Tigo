// Datos del responsable del tratamiento que muestran las páginas legales
// (/legal/privacidad, /legal/cookies y /legal/terminos).
//
// Son datos de la empresa, no del código: cada uno se lee, en este orden, de
//   1. window.__APP_CONFIG__.legal  (inyectado en tiempo de ejecución)
//   2. VITE_LEGAL_*                 (configurado al compilar)
// El repositorio no trae ninguno. Mientras falten, las páginas lo dicen de
// forma visible en vez de inventarlos: la política de tratamiento debe
// identificar al responsable (Decreto 1377 de 2013, artículo 13).

export interface LegalConfig {
  /** Nombre o razón social del responsable del tratamiento. */
  razonSocial: string;
  /** NIT, con dígito de verificación. */
  nit: string;
  /** Ciudad de domicilio. */
  domicilio: string;
  /** Dirección física. */
  direccion: string;
  /** Correo para consultas y reclamos de datos personales. */
  correo: string;
  /** Teléfono de contacto. */
  telefono: string;
  /** Área o persona encargada de atender las solicitudes de los titulares. */
  area: string;
  /** Fecha desde la que rige la política, como se quiera mostrar ("1 de enero de 2027"). */
  vigencia: string;
  /** Dirección de la política corporativa completa, si la empresa ya tiene una publicada. */
  politicaUrl: string;
}

const runtime = window.__APP_CONFIG__?.legal ?? {};
const env = import.meta.env;

function pick(fromRuntime: string | undefined, fromBuild: string | undefined): string {
  return (fromRuntime || fromBuild || '').trim();
}

/** Solo se enlazan direcciones https: un valor mal escrito no termina en un enlace raro. */
function httpsUrl(value: string): string {
  try {
    return new URL(value).protocol === 'https:' ? value : '';
  } catch {
    return '';
  }
}

export const LEGAL: LegalConfig = {
  razonSocial: pick(runtime.razonSocial, env.VITE_LEGAL_RAZON_SOCIAL),
  nit: pick(runtime.nit, env.VITE_LEGAL_NIT),
  domicilio: pick(runtime.domicilio, env.VITE_LEGAL_DOMICILIO),
  direccion: pick(runtime.direccion, env.VITE_LEGAL_DIRECCION),
  correo: pick(runtime.correo, env.VITE_LEGAL_CORREO),
  telefono: pick(runtime.telefono, env.VITE_LEGAL_TELEFONO),
  area: pick(runtime.area, env.VITE_LEGAL_AREA),
  vigencia: pick(runtime.vigencia, env.VITE_LEGAL_VIGENCIA),
  politicaUrl: httpsUrl(pick(runtime.politicaUrl, env.VITE_LEGAL_POLITICA_URL)),
};

/**
 * Lo mínimo para que un titular sepa quién trata sus datos y a dónde escribir:
 * sin esto la política no cumple y la página lo advierte.
 */
export const LEGAL_COMPLETO = Boolean(
  LEGAL.razonSocial && LEGAL.domicilio && LEGAL.direccion && LEGAL.correo && LEGAL.telefono,
);

/** Rutas públicas de las páginas legales. */
export const LEGAL_PATHS = {
  privacidad: '/legal/privacidad',
  cookies: '/legal/cookies',
  terminos: '/legal/terminos',
} as const;

export type LegalDoc = keyof typeof LEGAL_PATHS;

export const LEGAL_TITLES: Record<LegalDoc, string> = {
  privacidad: 'Tratamiento de datos personales',
  cookies: 'Cookies',
  terminos: 'Condiciones de uso',
};

/** El documento que corresponde a una ruta, o null si no es una página legal. */
export function legalDocFor(pathname: string): LegalDoc | null {
  const clean = pathname.replace(/\/+$/, '');
  if (clean === '/legal') return 'privacidad';
  for (const doc of Object.keys(LEGAL_PATHS) as LegalDoc[]) {
    if (LEGAL_PATHS[doc] === clean) return doc;
  }
  return null;
}
