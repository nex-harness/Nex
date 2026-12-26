// Desktop window theme sync: the mygo page bridge watches <meta name="theme-color"> in the
// page head and reports it through `theme-color`, which the Go shell listens to for native
// window background / titlebar button coloring. Keep it in sync with the root CSS theme.
const THEME_COLOR_COLOR_RE =
  /^(?:#[0-9a-fA-F]{3,8}|(?:rgb|rgba|hsl|hsla|oklch|oklab|lab|lch|color)\(\s*[0-9a-zA-Z%.,/+\-\s]+\)|[a-zA-Z]{3,20})$/;

const DEFAULT_BACKGROUND = {
  light: '#ffffff',
  dark: '#18191d',
};

function normalizeHostBackground(raw: string): string {
  const value = raw.trim();
  if (!value || value.length > 80 || /[;{}<>"'\\]/.test(value)) return '';
  return THEME_COLOR_COLOR_RE.test(value) ? value : '';
}

export function readHostBackgroundColor(): string {
  if (typeof document === 'undefined') return DEFAULT_BACKGROUND.light;
  const root = document.documentElement;
  let raw = '';
  try {
    raw = window.getComputedStyle(root).getPropertyValue('--color-background').trim();
  } catch {
    raw = '';
  }
  if (!raw) raw = root.style.getPropertyValue('--color-background').trim();
  const color = normalizeHostBackground(raw);
  if (color) return color;
  return root.classList.contains('dark') ? DEFAULT_BACKGROUND.dark : DEFAULT_BACKGROUND.light;
}

export function syncDesktopWindowThemeColor(): void {
  if (typeof document === 'undefined' || !document.head) return;
  const color = readHostBackgroundColor();
  let meta = document.head.querySelector<HTMLMetaElement>('meta[name="theme-color"]:not([media])');
  if (!meta) {
    meta = document.createElement('meta');
    meta.setAttribute('name', 'theme-color');
    meta.setAttribute('data-nex-theme-color', 'true');
    document.head.appendChild(meta);
  }
  if (meta.getAttribute('content') !== color) {
    meta.setAttribute('content', color);
  }
}

let desktopThemeSyncInstalled = false;

export function installDesktopThemeColorSync(): void {
  if (desktopThemeSyncInstalled || typeof window === 'undefined' || typeof document === 'undefined') {
    return;
  }
  desktopThemeSyncInstalled = true;
  const sync = () => syncDesktopWindowThemeColor();
  window.addEventListener('nex-theme-change', sync);
  if (typeof MutationObserver !== 'undefined') {
    const observer = new MutationObserver(sync);
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class', 'style', 'data-nex-theme', 'data-accent'],
    });
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', sync, { once: true });
  }
  if (typeof window.requestAnimationFrame === 'function') {
    window.requestAnimationFrame(sync);
  } else {
    sync();
  }
  window.setTimeout(sync, 0);
}
