import { useWindowDimensions } from 'react-native';

export interface ResponsiveLayoutInfo {
  width: number;
  height: number;
  isLandscape: boolean;
  /** True on iPad / tablets / wide foldables in landscape or wide portrait (>= 768pt). */
  isTablet: boolean;
  /** True when wide enough to render permanent split sidebar + chat pane side-by-side. */
  useSplitView: boolean;
  sidebarWidth: number;
  contentMaxWidth: number;
}

export function computeResponsiveLayout(width: number, height: number): ResponsiveLayoutInfo {
  const isLandscape = width > height;
  const isTablet = Math.min(width, height) >= 600 || width >= 768;
  const useSplitView = width >= 820;
  const sidebarWidth = width >= 1180 ? 320 : 288;
  const contentMaxWidth = 820;
  return {
    width,
    height,
    isLandscape,
    isTablet,
    useSplitView,
    sidebarWidth,
    contentMaxWidth,
  };
}

export function useResponsiveLayout(): ResponsiveLayoutInfo {
  const { width, height } = useWindowDimensions();
  return computeResponsiveLayout(width, height);
}
