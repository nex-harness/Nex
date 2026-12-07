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
import { ChevronLeft, ChevronRight, Server } from 'lucide-react-native';
import Constants from 'expo-constants';
import { formatMsg, type LocaleCode } from '@nex/shared';
import type { ThemePreference } from '@/theme/ThemeProvider';
import { useMobileStore } from '@/store/useMobileStore';
import { RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';
import { useResponsiveLayout } from '@/theme/useResponsiveLayout';

const THEMES: Array<{
  value: ThemePreference;
  key: 'mobile.settings.themeSystem' | 'mobile.settings.themeDark' | 'mobile.settings.themeLight';
}> = [
  { value: 'system', key: 'mobile.settings.themeSystem' },
  { value: 'dark', key: 'mobile.settings.themeDark' },
  { value: 'light', key: 'mobile.settings.themeLight' },
];
const LOCALES: Array<{ code: LocaleCode; label: string }> = [
  { code: 'zh-CN', label: '中文' },
  { code: 'en-US', label: 'English' },
];

export default function SettingsScreen() {
  const colors = useTheme();
  const layout = useResponsiveLayout();
  const router = useRouter();
  const serverUrl = useMobileStore((s) => s.serverUrl);
  const connected = useMobileStore((s) => s.connected);
  const locale = useMobileStore((s) => s.locale);
  const themePreference = useMobileStore((s) => s.themePreference);
  const expandThinking = useMobileStore((s) => s.expandThinking);
  const setLocale = useMobileStore((s) => s.setLocale);
  const setThemePreference = useMobileStore((s) => s.setThemePreference);
  const setExpandThinking = useMobileStore((s) => s.setExpandThinking);

  const appVersion = Constants.expoConfig?.version || '0.7.2';

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: colors.background }]}>
      <View style={[styles.header, { borderBottomColor: colors.border }]}>
        <Pressable onPress={() => router.back()} hitSlop={10} style={styles.backBtn}>
          <ChevronLeft size={22} color={colors.foreground} />
        </Pressable>
        <Text style={[styles.title, { color: colors.foreground }]}>
          {formatMsg(locale, 'mobile.settings.title')}
        </Text>
        <View style={styles.backBtn} />
      </View>

      <ScrollView
        contentContainerStyle={[styles.content, layout.isTablet && styles.tabletContent]}
      >
        <View style={[styles.card, { backgroundColor: colors.card, borderColor: colors.border }]}>
          <Text style={[styles.label, { color: colors.foregroundSubtlest }]}>
            {formatMsg(locale, 'mobile.settings.appearance')}
          </Text>
          <View style={styles.segmented}>
            {THEMES.map((pref) => {
              const active = pref.value === themePreference;
              return (
                <Pressable
                  key={pref.value}
                  onPress={() => setThemePreference(pref.value)}
                  style={[
                    styles.segBtn,
                    {
                      backgroundColor: active ? colors.primary : colors.surface,
                      borderColor: active ? colors.primary : colors.border,
                    },
                  ]}
                >
                  <Text
                    style={{
                      color: active ? colors.primaryForeground : colors.foreground,
                      fontWeight: '600',
                      fontSize: 13,
                    }}
                  >
                    {formatMsg(locale, pref.key)}
                  </Text>
                </Pressable>
              );
            })}
          </View>

          <Text style={[styles.label, { color: colors.foregroundSubtlest, marginTop: 14 }]}>
            {formatMsg(locale, 'mobile.settings.language')}
          </Text>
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
                  <Text
                    style={{
                      color: active ? colors.primaryForeground : colors.foreground,
                      fontWeight: '600',
                      fontSize: 13,
                    }}
                  >
                    {loc.label}
                  </Text>
                </Pressable>
              );
            })}
          </View>

          <View style={[styles.switchRow, { borderTopColor: colors.border }]}>
            <Text style={[styles.switchLabel, { color: colors.foreground }]}>
              {formatMsg(locale, 'mobile.settings.expandThinking')}
            </Text>
            <Switch value={expandThinking} onValueChange={setExpandThinking} />
          </View>
        </View>

        {/* Quick link to Servers VC */}
        <Pressable
          onPress={() => router.push('/servers')}
          style={[styles.linkCard, { backgroundColor: colors.card, borderColor: colors.border }]}
        >
          <Server size={17} color={connected ? colors.success : colors.warning} />
          <View style={{ flex: 1, minWidth: 0 }}>
            <Text style={[styles.linkTitle, { color: colors.foreground }]}>
              {formatMsg(locale, 'mobile.servers.title')}
            </Text>
            <Text numberOfLines={1} style={[styles.linkSub, { color: colors.foregroundSubtlest }]}>
              {serverUrl}
            </Text>
          </View>
          <ChevronRight size={17} color={colors.foregroundSubtlest} />
        </Pressable>

        <View style={styles.versionRow}>
          <Text style={{ color: colors.foregroundSubtlest, fontSize: 12.5 }}>
            Nex · {formatMsg(locale, 'mobile.settings.version')} {appVersion}
          </Text>
        </View>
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
    paddingHorizontal: SPACING.md,
    paddingVertical: 12,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  backBtn: {
    width: 34,
    height: 34,
    alignItems: 'center',
    justifyContent: 'center',
  },
  title: { fontSize: 17, fontWeight: '600' },
  content: { padding: SPACING.lg, gap: SPACING.lg },
  tabletContent: { width: '100%', maxWidth: 680, alignSelf: 'center' },
  card: {
    borderRadius: RADIUS.lg,
    borderWidth: StyleSheet.hairlineWidth,
    padding: SPACING.lg,
    gap: 10,
  },
  label: {
    fontSize: 12,
    fontWeight: '600',
    textTransform: 'uppercase',
    letterSpacing: 0.4,
  },
  segmented: { flexDirection: 'row', gap: 8 },
  segBtn: {
    flex: 1,
    height: 38,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  switchRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    marginTop: 12,
    paddingTop: 14,
    borderTopWidth: StyleSheet.hairlineWidth,
    gap: 12,
  },
  switchLabel: { fontSize: 14.5, flex: 1 },
  linkCard: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    borderRadius: RADIUS.lg,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: SPACING.lg,
    paddingVertical: 14,
  },
  linkTitle: { fontSize: 15, fontWeight: '600' },
  linkSub: { fontSize: 12, marginTop: 2 },
  versionRow: { alignItems: 'center', paddingTop: 8 },
});
