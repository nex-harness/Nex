import { describe, expect, it } from 'vitest';
import { apiErrorCode, checkPasswordPolicy, isStrongPassword } from '../core/passwordPolicy';

describe('passwordPolicy', () => {
  it('requires 20+ chars with upper, lower, digit and special', () => {
    expect(isStrongPassword('Correct-Horse-Battery-9-Staple')).toBe(true);
    expect(isStrongPassword('Aa1!Aa1!Aa1!Aa1!Aa1!')).toBe(true);
    expect(isStrongPassword('Aa1!Aa1!Aa1!Aa1!Aa1')).toBe(false);
    expect(isStrongPassword('aaaaaaaaaaaaaaaaaaa1!')).toBe(false);
    expect(isStrongPassword('AAAAAAAAAAAAAAAAAAA1!')).toBe(false);
    expect(isStrongPassword('Aaaaaaaaaaaaaaaaaaaa!')).toBe(false);
    expect(isStrongPassword('Aaaaaaaaaaaaaaaaaaaa1')).toBe(false);
    expect(isStrongPassword('Aaaaaaaaa aaaaaaaaaa1')).toBe(false);
  });

  it('reports individual rules', () => {
    expect(checkPasswordPolicy('a1')).toEqual({ length: false, upper: false, lower: true, digit: true, special: false });
  });

  it('extracts API error codes', () => {
    expect(apiErrorCode(new Error('API 400: {"error":"x","code":"weak_password"}'))).toBe('weak_password');
    expect(apiErrorCode(new Error('API 500: boom'))).toBe('');
  });
});
