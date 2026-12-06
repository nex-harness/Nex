import React from 'react';
import {
  Pressable,
  ScrollView,
  StyleSheet,
  Switch,
  Text,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';
import { LogOut, Server, X } from 'lucide-react-native';
import type { LocaleCode } from '@nex/shared';
import type { ThemePreference } from '@/theme/ThemeProvider';
import { useMobileStore } from '@/store/useMobileStore';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

const THEMES: ThemePreference[] = ['system', 'dark', 'light'];
const LOCALES: Array<{ code: LocaleCode; label: string }> = [
  { code: 'zh-CN', label: '中文' },
  { code: 'en-US', label: 'English' },
];

export default function SettingsScreen() {
  const colors = useTheme();
  const router = useRouter();
  const serverUrl = useMobileStore((s) => s.serverUrl);
  const connected = useMobileStore((s) => s.connected);
  const locale = useMobileStore((s) => s.locale);
  const themePreference = useMobileStore((s) => s.themePreference);
  const expandThinking = useMobileStore((s) => s.expandThinking);
  const setLocale = useMobileStore((s) => s.setLocale);
  const setThemePreference = useMobileStore((s) => s.setThemePreference);
  const setExpandThinking = useMobileStore((s) => s.setExpandThinking);
  const disconnectServer = useMobileStore((s) => s.disconnectServer);

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: colors.background }]}>
      <View style={[styles.header, { borderBottomColor: colors.border }]}>
        <Text style={[styles.title, { color: colors.foreground }]}>Settings</Text>
        <Pressable onPress={() => router.back()} hitSlop={10}>
          <X size={20} color={colors.foregroundSubtle} />
        </Pressable>
      </View>

      <ScrollView contentContainerStyle={styles.content}>
        <View style={[styles.card, { backgroundColor: colors.card, borderColor: colors.border }]}>
          <View style={styles.row}>
            <Server size={16} color={connected ? colors.success : colors.warning} />
            <View style={styles.rowBody}>
              <Text style={[styles.rowTitle, { color: colors.foreground }]}>Connected Server</Text>
              <Text numberOfLines={1} style={[styles.mono, { color: colors.foregroundSubtlest }]}>
                {serverUrl || 'Not connected'}
              </Text>
            </View>
          </View>
        </View>

        <View style={[styles.card, { backgroundColor: colors.card, borderColor: colors.border }]}>
          <Text style={[styles.label, { color: colors.foregroundSubtlest }]}>APPEARANCE</Text>
          <View style={styles.segmented}>
            {THEMES.map((pref) => {
              const active = pref === themePreference;
              return (
                <Pressable
                  key={pref}
                  onPress={() => setThemePreference(pref)}
                  style={[
                    styles.segBtn,
                    {
                      backgroundColor: active ? colors.primary : colors.surface,
                      borderColor: active ? colors.primary : colors.border,
                    },
                  ]}
                >
                  <Text style={{ color: active ? colors.primaryForeground : colors.foreground, fontWeight: '600', fontSize: 13 }}>
                    {pref}
                  </Text>
                </Pressable>
              );
            })}
          </View>

          <Text style={[styles.label, { color: colors.foregroundSubtlest, marginTop: 14 }]}>LANGUAGE</Text>
          <View style={styles.segmented}>
            {LOCALES.map((loc) => {
              const active = loc.code === locale;
              return (
                <Pressable
                  key={loc.code}
                  onPress={() => setLocale(loc.code)}
                  style={[
                    styles.segBtn,
                    {
                      backgroundColor: active ? colors.primary : colors.surface,
                      borderColor: active ? colors.primary : colors.border,
                    },
                  ]}
                >
                  <Text style={{ color: active ? colors.primaryForeground : colors.foreground, fontWeight: '600', fontSize: 13 }}>
                    {loc.label}
                  </Text>
                </Pressable>
              );
            })}
          </View>

          <View style={[styles.switchRow, { borderTopColor: colors.border }]}>
            <Text style={[styles.rowTitle, { color: colors.foreground }]}>
              Expand thinking blocks by default
            </Text>
            <Switch value={expandThinking} onValueChange={setExpandThinking} />
          </View>
        </View>

        <Pressable
          onPress={() => {
            disconnectServer();
            router.replace('/connect');
          }}
          style={[styles.dangerBtn, { backgroundColor: colors.destructiveSurface, borderColor: colors.destructive }]}
        >
          <LogOut size={16} color={colors.destructive} />
          <Text style={[styles.dangerText, { color: colors.destructive }]}>Switch Server / Disconnect</Text>
        </Pressable>
      </ScrollView>
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safe: { flex: 1 },
  header: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: SPACING.lg,
    paddingVertical: 14,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  title: { fontSize: 18, fontWeight: '700' },
  content: { padding: SPACING.lg, gap: 16 },
  card: {
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    padding: SPACING.lg,
    gap: 8,
  },
  row: { flexDirection: 'row', alignItems: 'center', gap: 10 },
  rowBody: { flex: 1, minWidth: 0 },
  rowTitle: { fontSize: 14.5, fontWeight: '500' },
  mono: { fontFamily: MONO_FONT, fontSize: 12, marginTop: 2 },
  label: { fontSize: 11, fontWeight: '600', letterSpacing: 0.6 },
  segmented: { flexDirection: 'row', gap: 8 },
  segBtn: {
    flex: 1,
    height: 36,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  switchRow: {
    marginTop: 12,
    paddingTop: 12,
    borderTopWidth: StyleSheet.hairlineWidth,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 12,
  },
  dangerBtn: {
    height: 44,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 8,
  },
  dangerText: { fontSize: 14.5, fontWeight: '600' },
});
