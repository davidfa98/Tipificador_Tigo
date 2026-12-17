// Reglas de gobernanza de datos en el navegador. Reproducen las del backend
// (services/shared/governance) para dar validación inmediata; el backend
// siempre vuelve a validar.

const ACCENTS: Record<string, string> = {
  Á: 'A', À: 'A', Ä: 'A', Â: 'A', É: 'E', È: 'E', Ë: 'E', Ê: 'E', Í: 'I', Ì: 'I', Ï: 'I', Î: 'I',
  Ó: 'O', Ò: 'O', Ö: 'O', Ô: 'O', Ú: 'U', Ù: 'U', Ü: 'U', Û: 'U',
};

export function collapseSpaces(s: string): string {
  return s.trim().split(/\s+/).filter(Boolean).join(' ');
}

/** Mayúsculas, sin tildes (conserva la Ñ) y sin espacios dobles. */
export function normalizeName(s: string): string {
  return collapseSpaces(s)
    .toUpperCase()
    .replace(/[ÁÀÄÂÉÈËÊÍÌÏÎÓÒÖÔÚÙÜÛ]/g, (c) => ACCENTS[c] ?? c);
}

/**
 * Frase corta: sin espacios dobles ni en los extremos y con la primera letra
 * en mayúscula. Es la forma del texto de «¿Cuál otro motivo?».
 */
export function normalizeSentence(s: string): string {
  const clean = collapseSpaces(s);
  const [first = ''] = [...clean];
  return first.toUpperCase() + clean.slice(first.length);
}

export function validName(normalized: string, min = 3, max = 120): boolean {
  const n = [...normalized].length;
  return n >= min && n <= max && /^[A-ZÑ][A-ZÑ '.-]*$/.test(normalized);
}

export function normalizeDocument(s: string): string {
  return s.trim().replace(/[\s.,-]/g, '').toUpperCase();
}

export function validDocument(doc: string, pattern: string | null | undefined, fallback: string): boolean {
  try {
    return new RegExp(pattern && pattern.trim() ? pattern : fallback).test(doc);
  } catch {
    return false;
  }
}

/** Deja solo dígitos y limita al largo permitido mientras el usuario escribe. */
export function onlyDigits(s: string, max = 10): string {
  return s.replace(/\D/g, '').slice(0, max);
}

export function validPhone(s: string, digits = 10): boolean {
  return new RegExp(`^[0-9]{${digits}}$`).test(s);
}

/** Cédula con la que se ingresa: solo dígitos, sin puntos ni espacios. */
export function normalizeCedula(s: string): string {
  return s.replace(/\D/g, '').slice(0, 12);
}

export function validCedula(s: string): boolean {
  return /^[0-9]{5,12}$/.test(s);
}

// Misma regla que governance.ValidEmail en el backend.
const EMAIL_RE =
  /^[A-Za-z0-9._%+-]+@[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)*\.[A-Za-z]{2,}$/;

/** Correo en minúsculas y sin espacios en los extremos. */
export function normalizeEmail(s: string): string {
  return s.trim().toLowerCase();
}

export function validEmail(s: string): boolean {
  return s.length <= 254 && EMAIL_RE.test(s);
}

export function passwordProblem(password: string, username: string): string {
  if ([...password].length < 8) return 'La contraseña debe tener al menos 8 caracteres.';
  if (new TextEncoder().encode(password).length > 72) return 'La contraseña no puede superar 72 caracteres.';
  if (!/\p{L}/u.test(password) || !/\p{Nd}/u.test(password)) return 'La contraseña debe incluir letras y números.';
  if (password.toLowerCase() === username.toLowerCase()) return 'La contraseña no puede ser igual a tu cédula.';
  return '';
}
