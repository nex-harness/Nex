import React, { useEffect } from 'react';
import { AppState } from 'react-native';
import { Stack } from 'expo-router';
import { StatusBar } from 'expo-status-bar';
import { SafeAreaProvider } from 'react-native-safe-area-context';
import { ThemeProvider, useTheme } from '@/theme/ThemeProvider';
import { useMobileStore } from '@/store/useMobileStore';

function RootNavigator() {
  const colors = useTheme();
  return (
    <>
      <StatusBar style={colors.isDark ? 'light' : 'dark'} />
      <Stack
        screenOptions={{
          headerShown: false,
          contentStyle: { backgroundColor: colors.background },
        }}
      >
        <Stack.Screen name="index" />
        <Stack.Screen name="connect" />
        <Stack.Screen name="chat" />
        <Stack.Screen name="sessions" options={{ presentation: 'modal' }} />
        <Stack.Screen name="settings" options={{ presentation: 'modal' }} />
      </Stack>
    </>
  );
}

export default function RootLayout() {
  const themePreference = useMobileStore((s) => s.themePreference);
  const bootstrap = useMobileStore((s) => s.bootstrap);
  const onAppForeground = useMobileStore((s) => s.onAppForeground);

  useEffect(() => {
    void bootstrap();
  }, [bootstrap]);

  useEffect(() => {
    let prev: string = AppState.currentState || 'active';
    const sub = AppState.addEventListener('change', (next) => {
      if (prev.match(/inactive|background/) && next === 'active') {
        void onAppForeground();
      }
      prev = next;
    });
    return () => sub.remove();
  }, [onAppForeground]);

  return (
    <SafeAreaProvider>
      <ThemeProvider preference={themePreference}>
        <RootNavigator />
      </ThemeProvider>
    </SafeAreaProvider>
  );
}
