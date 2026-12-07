import React from 'react';
import { StyleSheet } from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';
import { SessionsPanel } from '@/components/SessionsPanel';
import { useTheme } from '@/theme/ThemeProvider';

export default function SessionsScreen() {
  const colors = useTheme();
  const router = useRouter();
  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: colors.background }]}>
      <SessionsPanel
        mode="modal"
        onClose={() => router.back()}
        onSelected={() => router.back()}
      />
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safe: { flex: 1 },
});
