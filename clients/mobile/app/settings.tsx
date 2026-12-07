import React, { useState } from 'react';
import {
  ActivityIndicator,
  Pressable,
  ScrollView,
  StyleSheet,
  Switch,
  Text,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';
import { Check, LogOut, Plus, Server, Trash2, X } from 'lucide-react-native';
import { formatMsg, type LocaleCode } from '@nex/shared';
import type { ThemePreference } from '@/theme/ThemeProvider';
import { useMobileStore, type SavedServerProfile } from '@/store/useMobileStore';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';
import { useResponsiveLayout } from '@/theme/useResponsiveLayout';

const THEMES: Array<{ value: ThemePreference; key: 'mobile.settings.themeSystem' | 'mobile.settings.themeDark' | 'mobile.settings.themeLight' }> = [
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
  const savedServers = useMobileStore((s) => s.savedServers);
  const connected = useMobileStore((s) => s.connected);
  const locale = useMobileStore((s) => s.locale);
  const themePreference = useMobileStore((s) => s.themePreference);
  const expandThinking = useMobileStore((s) => s.expandThinking);
  const setLocale = useMobileStore((s) => s.setLocale);
  const setThemePreference = useMobileStore((s) => s.setThemePreference);
  const setExpandThinking = useMobileStore((s) => s.setExpandThinking);
  const switchServer = useMobileStore((s) => s.switchServer);
  const removeSavedServer = useMobileStore((s) => s.removeSavedServer);
  const disconnectServer = useMobileStore((s) => s.disconnectServer);

  const [switchingUrl, setSwitchingUrl] = useState('');
  const [switchError, setSwitchError] = useState('');

  const handleSwitch = async (profile: SavedServerProfile) => {
    if (profile.url === serverUrl) return;
    setSwitchingUrl(profile.url);
    setSwitchError('');
    const res = await switchServer(profile);
    setSwitchingUrl('');
    if (!res.ok) {
      setSwitchError(res.error || 'Failed to switch server');
      return;
    }
    if (res.needsLogin) {
      router.replace('/connect');
      return;
    }
    router.back();
  };

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: colors.background }]}>
      <View style={[styles.header, { borderBottomColor: colors.border }]}>
        <Text style={[styles.title, { color: colors.foreground }]}>
          {formatMsg(locale, 'mobile.settings.title')}
        </Text>
        <Pressable onPress={() => router.back()} hitSlop={10}>
          <X size={20} color={colors.foregroundSubtle} />
        </Pressable>
      </View>

      <ScrollView
        contentContainerStyle={[styles.content, layout.isTablet && styles.tabletContent]}
      >
        {/* Multi-Server Switcher */}
        <View style={[styles.card, { backgroundColor: colors.card, borderColor: colors.border }]}>
          <Text style={[styles.label, { color: colors.foregroundSubtlest }]}>
            {formatMsg(locale, 'mobile.settings.servers')}
          </Text>

          <View style={styles.serverList}>
            {savedServers.map((srv) => {
              const isCurrent = srv.url === serverUrl;
              const isSwitching = switchingUrl === srv.url;
              return (
                <Pressable
                  key={srv.id}
                  onPress={() => void handleSwitch(srv)}
                  style={[
                    styles.serverRow,
                    {
                      backgroundColor: isCurrent ? colors.cardSelected : colors.surface,
                      borderColor: isCurrent ? colors.brandBlue : colors.border,
                    },
                  ]}
                >
                  <Server
                    size={15}
                    color={
                      isCurrent
                        ? connected
                          ? colors.success
                          : colors.warning
                        : colors.foregroundSubtlest
                    }
                  />
                  <View style={styles.rowBody}>
                    <View style={styles.serverTitleRow}>
                      <Text numberOfLines={1} style={[styles.rowTitle, { color: colors.foreground }]}>
                        {srv.name}
                      </Text>
                      {isCurrent && (
                        <View style={[styles.badge, { backgroundColor: connected ? colors.successSurface : colors.warningSurface }]}>
                          <Text style={{ color: connected ? colors.success : colors.warning, fontSize: 10.5, fontWeight: '600' }}>
                            {formatMsg(locale, connected ? 'mobile.settings.connected' : 'mobile.settings.offline')}
                          </Text>
                        </View>
                      )}
                    </View>
                    <Text numberOfLines={1} style={[styles.mono, { color: colors.foregroundSubtlest }]}>
                      {srv.url}
                    </Text>
                  </View>
                  {isSwitching ? (
                    <ActivityIndicator size="small" color={colors.brandBlue} />
                  ) : isCurrent ? (
                    <Check size={16} color={colors.brandBlue} />
                  ) : (
                    <View style={styles.serverActions}>
                      <Text style={{ color: colors.brandBlue, fontSize: 12.5, fontWeight: '600' }}>
                        {formatMsg(locale, 'mobile.settings.switchServer')}
                      </Text>
                      <Pressable
                        onPress={(e) => {
                          e.stopPropagation();
                          removeSavedServer(srv.id);
                        }}
                        hitSlop={8}
                      >
                        <Trash2 size={14} color={colors.foregroundSubtlest} />
                      </Pressable>
                    </View>
                  )}
                </Pressable>
              );
            })}
          </View>

          {Boolean(switchError) && (
            <Text style={{ color: colors.destructive, fontSize: 12 }}>{switchError}</Text>
          )}

          <Pressable
            onPress={() => router.push({ pathname: '/connect', params: { mode: 'add' } })}
            style={[styles.addServerBtn, { borderColor: colors.borderStrong, backgroundColor: colors.surface }]}
          >
            <Plus size={15} color={colors.foreground} />
            <Text style={[styles.addServerText, { color: colors.foreground }]}>
              {formatMsg(locale, 'mobile.settings.addServer')}
            </Text>
          </Pressable>
        </View>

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
            <Text style={[styles.rowTitle, { color: colors.foreground, flex: 1 }]}>
              {formatMsg(locale, 'mobile.settings.expandThinking')}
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
          <Text style={[styles.dangerText, { color: colors.destructive }]}>
            {formatMsg(locale, 'mobile.settings.disconnect')}
          </Text>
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
  content: { padding: SPACING.lg, gap: 16, paddingBottom: 32 },
  tabletContent: { width: '100%', maxWidth: 620, alignSelf: 'center' },
  card: {
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    padding: SPACING.lg,
    gap: 10,
  },
  serverList: { gap: 8 },
  serverRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 12,
    paddingVertical: 10,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
  },
  serverTitleRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
  },
  badge: {
    paddingHorizontal: 6,
    paddingVertical: 1.5,
    borderRadius: RADIUS.pill,
  },
  serverActions: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
  },
  addServerBtn: {
    height: 38,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 6,
  },
  addServerText: {
    fontSize: 13.5,
    fontWeight: '600',
  },
  rowBody: { flex: 1, minWidth: 0 },
  rowTitle: { fontSize: 14.5, fontWeight: '500' },
  mono: { fontFamily: MONO_FONT, fontSize: 12, marginTop: 2 },
  label: { fontSize: 11, fontWeight: '600', letterSpacing: 0.6, textTransform: 'uppercase' },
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
