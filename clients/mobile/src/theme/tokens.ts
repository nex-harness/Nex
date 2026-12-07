import { Platform } from 'react-native';

export interface NexThemeColors {
  isDark: boolean;
  background: string;
  header: string;
  panel: string;
  sidebar: string;
  surface: string;
  surfaceElevated: string;
  userBubble: string;
  card: string;
  cardSelected: string;
  input: string;
  tag: string;
  foreground: string;
  foregroundSubtle: string;
  foregroundSubtlest: string;
  border: string;
  borderStrong: string;
  primary: string;
  primaryForeground: string;
  brandBlue: string;
  success: string;
  successSurface: string;
  warning: string;
  warningSurface: string;
  destructive: string;
  destructiveSurface: string;
  diffAddedBg: string;
  diffAddedFg: string;
  diffRemovedBg: string;
  diffRemovedFg: string;
}

export const LIGHT_THEME: NexThemeColors = {
  isDark: false,
  background: '#F8F8F8',
  header: '#FFFFFF',
  panel: '#FFFFFF',
  sidebar: '#F0F0F0',
  surface: 'rgba(13, 13, 13, 0.035)',
  surfaceElevated: '#FFFFFF',
  userBubble: 'rgba(13, 13, 13, 0.05)',
  card: '#FFFFFF',
  cardSelected: '#F2F2F4',
  input: '#FFFFFF',
  tag: '#E6E6E6',
  foreground: '#1F1F21',
  foregroundSubtle: 'rgba(31, 31, 33, 0.68)',
  foregroundSubtlest: 'rgba(31, 31, 33, 0.46)',
  border: 'rgba(13, 13, 13, 0.10)',
  borderStrong: 'rgba(13, 13, 13, 0.18)',
  primary: '#111111',
  primaryForeground: '#FFFFFF',
  brandBlue: '#0B7FFF',
  success: '#1E8A3E',
  successSurface: '#EAF7EE',
  warning: '#E07B00',
  warningSurface: 'rgba(224, 123, 0, 0.12)',
  destructive: '#E03131',
  destructiveSurface: 'rgba(224, 49, 49, 0.10)',
  diffAddedBg: 'rgba(30, 138, 62, 0.12)',
  diffAddedFg: '#166B32',
  diffRemovedBg: 'rgba(224, 49, 49, 0.12)',
  diffRemovedFg: '#B42020',
};

export const DARK_THEME: NexThemeColors = {
  isDark: true,
  background: '#161616',
  header: '#1E1E1F',
  panel: '#202022',
  sidebar: '#161616',
  surface: 'rgba(255, 255, 255, 0.05)',
  surfaceElevated: '#262628',
  userBubble: 'rgba(255, 255, 255, 0.09)',
  card: '#242426',
  cardSelected: '#2F2F32',
  input: '#252527',
  tag: '#333336',
  foreground: '#F5F5F5',
  foregroundSubtle: 'rgba(240, 240, 240, 0.74)',
  foregroundSubtlest: 'rgba(240, 240, 240, 0.48)',
  border: 'rgba(255, 255, 255, 0.10)',
  borderStrong: 'rgba(255, 255, 255, 0.18)',
  primary: '#FFFFFF',
  primaryForeground: '#111111',
  brandBlue: '#4099FF',
  success: '#46BF72',
  successSurface: 'rgba(70, 191, 114, 0.16)',
  warning: '#FF8A30',
  warningSurface: 'rgba(255, 138, 48, 0.16)',
  destructive: '#FF5C5C',
  destructiveSurface: 'rgba(255, 92, 92, 0.16)',
  diffAddedBg: 'rgba(70, 191, 114, 0.16)',
  diffAddedFg: '#87D9A4',
  diffRemovedBg: 'rgba(255, 92, 92, 0.16)',
  diffRemovedFg: '#FFA3A3',
};

export const MONO_FONT = Platform.select({
  ios: 'Menlo',
  android: 'monospace',
  default: 'monospace',
});

export const SPACING = {
  xs: 4,
  sm: 8,
  md: 12,
  lg: 16,
  xl: 20,
} as const;

export const RADIUS = {
  sm: 8,
  md: 12,
  lg: 16,
  pill: 999,
} as const;
