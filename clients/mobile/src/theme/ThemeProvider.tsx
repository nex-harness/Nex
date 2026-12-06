import React, { createContext, useContext, useMemo } from 'react';
import { useColorScheme } from 'react-native';
import { DARK_THEME, LIGHT_THEME, type NexThemeColors } from './tokens';

export type ThemePreference = 'system' | 'dark' | 'light';

interface ThemeContextValue {
  colors: NexThemeColors;
  preference: ThemePreference;
}

const ThemeContext = createContext<ThemeContextValue>({
  colors: DARK_THEME,
  preference: 'system',
});

export function ThemeProvider({
  preference,
  children,
}: {
  preference: ThemePreference;
  children: React.ReactNode;
}) {
  const systemScheme = useColorScheme();
  const value = useMemo<ThemeContextValue>(() => {
    const resolvedDark =
      preference === 'dark' ? true : preference === 'light' ? false : systemScheme !== 'light';
    return {
      colors: resolvedDark ? DARK_THEME : LIGHT_THEME,
      preference,
    };
  }, [preference, systemScheme]);

  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>;
}

export function useTheme(): NexThemeColors {
  return useContext(ThemeContext).colors;
}
