import React from 'react';
import { ActivityIndicator, StyleSheet, View } from 'react-native';
import { Redirect } from 'expo-router';
import { useMobileStore } from '@/store/useMobileStore';
import { useTheme } from '@/theme/ThemeProvider';

export default function IndexGate() {
  const colors = useTheme();
  const hydrated = useMobileStore((s) => s.hydrated);
  const serverUrl = useMobileStore((s) => s.serverUrl);
  const authenticated = useMobileStore((s) => s.authenticated);

  if (!hydrated) {
    return (
      <View style={[styles.center, { backgroundColor: colors.background }]}>
        <ActivityIndicator size="large" color={colors.foregroundSubtle} />
      </View>
    );
  }

  if (serverUrl && authenticated) {
    return <Redirect href="/chat" />;
  }
  return <Redirect href="/connect" />;
}

const styles = StyleSheet.create({
  center: {
    flex: 1,
    alignItems: 'center',
    justifyContent: 'center',
  },
});
