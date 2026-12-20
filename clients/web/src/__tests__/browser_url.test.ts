import { describe, expect, it } from 'vitest';
import { normalizeBrowserURL } from '../features/BrowserTabPanel';

describe('normalizeBrowserURL', () => {
  it('preserves explicit http, https, and about schemes', () => {
    expect(normalizeBrowserURL('https://example.com/path')).toBe('https://example.com/path');
    expect(normalizeBrowserURL('http://localhost:3000/login')).toBe('http://localhost:3000/login');
    expect(normalizeBrowserURL('about:blank')).toBe('about:blank');
  });

  it('defaults localhost, loopback, .local, and RFC1918 LAN addresses to http://', () => {
    expect(normalizeBrowserURL('localhost:3000')).toBe('http://localhost:3000');
    expect(normalizeBrowserURL('localhost:5173/dashboard?tab=1')).toBe('http://localhost:5173/dashboard?tab=1');
    expect(normalizeBrowserURL('127.0.0.1:8080/api')).toBe('http://127.0.0.1:8080/api');
    expect(normalizeBrowserURL('192.168.1.42:3000')).toBe('http://192.168.1.42:3000');
    expect(normalizeBrowserURL('10.0.0.5:9000')).toBe('http://10.0.0.5:9000');
    expect(normalizeBrowserURL('[::1]:8080')).toBe('http://[::1]:8080');
    expect(normalizeBrowserURL('mybox.local:4000')).toBe('http://mybox.local:4000');
  });

  it('defaults public domains to https://', () => {
    expect(normalizeBrowserURL('example.com')).toBe('https://example.com');
    expect(normalizeBrowserURL('github.com/nex-harness/Nex')).toBe('https://github.com/nex-harness/Nex');
  });

  it('returns empty string for blank input', () => {
    expect(normalizeBrowserURL('   ')).toBe('');
  });
});
