// Strong-password policy required for desktop LAN access. Mirrors pkg/server/lan_access.go isStrongPassword.
export const MIN_STRONG_PASSWORD_LENGTH = 20;

export interface PasswordPolicyChecks {
  length: boolean;
  upper: boolean;
  lower: boolean;
  digit: boolean;
  special: boolean;
}

export function checkPasswordPolicy(pwd: string): PasswordPolicyChecks {
  return {
    length: Array.from(pwd).length >= MIN_STRONG_PASSWORD_LENGTH,
    upper: /\p{Lu}/u.test(pwd),
    lower: /\p{Ll}/u.test(pwd),
    digit: /\p{Nd}/u.test(pwd),
    special: /[\p{P}\p{S}]/u.test(pwd),
  };
}

export function isStrongPassword(pwd: string): boolean {
  const c = checkPasswordPolicy(pwd);
  return c.length && c.upper && c.lower && c.digit && c.special;
}

// Extracts the machine-readable `code` from apiFetch errors shaped like `API 400: {"error":"…","code":"…"}`.
export function apiErrorCode(err: unknown): string {
  const msg = err instanceof Error ? err.message : String(err ?? '');
  const idx = msg.indexOf('{');
  if (idx < 0) return '';
  try {
    const parsed = JSON.parse(msg.slice(idx)) as { code?: unknown };
    return typeof parsed.code === 'string' ? parsed.code : '';
  } catch {
    return '';
  }
}
