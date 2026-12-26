export function isMacOSPlatform(): boolean {
  if (typeof navigator === 'undefined') return false;
  const platform = (navigator.platform || '').toLowerCase();
  if (platform) return platform.includes('mac');
  const ua = (navigator.userAgent || '').toLowerCase();
  return ua.includes('macintosh') || ua.includes('mac os x') || ua.includes('darwin');
}

export function matchesCommandPalette(e: KeyboardEvent): boolean {
  if (e.defaultPrevented || e.isComposing || e.repeat || e.shiftKey || e.altKey || e.key.toLowerCase() !== 'k') return false;
  if (isMacOSPlatform()) return e.metaKey && !e.ctrlKey;
  // Ctrl+K is line editing in text fields and terminal emulators.
  return e.ctrlKey && !e.metaKey && !(e.target instanceof Element &&
    e.target.closest('input, textarea, [contenteditable=true], [role=textbox], .xterm'));
}
