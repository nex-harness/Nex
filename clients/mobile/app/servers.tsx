import React, { useState } from 'react';
import {
  ActivityIndicator,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';
import { Check, ChevronLeft, LogOut, Plus, Server, ShieldCheck, Trash2 } from 'lucide-react-native';
import { formatMsg } from '@nex/shared';
import { useMobileStore, type SavedServerProfile } from '@/store/useMobileStore';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';
import { useResponsiveLayout } from '@/theme/useResponsiveLayout';

export default function ServersScreen() {
  const colors = useTheme();
  const layout = useResponsiveLayout();
  const router = useRouter();
  const serverUrl = useMobileStore((s) => s.serverUrl);
  const savedServers = useMobileStore((s) => s.savedServers);
  const connected = useMobileStore((s) => s.connected);
  const locale = useMobileStore((s) => s.locale);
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
        <Pressable onPress={() => router.back()} hitSlop={10} style={styles.backBtn}>
          <ChevronLeft size={22} color={colors.foreground} />
        </Pressable>
        <Text style={[styles.title, { color: colors.foreground }]}>
          {formatMsg(locale, 'mobile.servers.title')}
        </Text>
        <View style={styles.backBtn} />
      </View>

      <ScrollView
        contentContainerStyle={[styles.content, layout.isTablet && styles.tabletContent]}
      >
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
                    size={16}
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
                        <View
                          style={[
                            styles.badge,
                            { backgroundColor: connected ? colors.successSurface : colors.warningSurface },
                          ]}
                        >
                          <Text
                            style={{
                              color: connected ? colors.success : colors.warning,
                              fontSize: 10.5,
                              fontWeight: '600',
                            }}
                          >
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
            style={[
              styles.addServerBtn,
              { borderColor: colors.borderStrong, backgroundColor: colors.surface },
            ]}
          >
            <Plus size={15} color={colors.foreground} />
            <Text style={[styles.addServerText, { color: colors.foreground }]}>
              {formatMsg(locale, 'mobile.settings.addServer')}
            </Text>
          </Pressable>
        </View>

        <View style={[styles.noteCard, { backgroundColor: colors.surface, borderColor: colors.border }]}>
          <ShieldCheck size={16} color={colors.success} />
          <Text style={[styles.noteText, { color: colors.foregroundSubtle }]}>
            {formatMsg(locale, 'mobile.servers.keychainNote')}
          </Text>
        </View>

        <Pressable
          onPress={async () => {
            await disconnectServer();
            router.replace('/connect');
          }}
          style={[
            styles.logoutBtn,
            { backgroundColor: colors.destructiveSurface, borderColor: colors.destructive },
          ]}
        >
          <LogOut size={16} color={colors.destructive} />
          <Text style={{ color: colors.destructive, fontWeight: '600', fontSize: 14 }}>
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
  serverList: { gap: 8 },
  serverRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 12,
    paddingVertical: 11,
  },
  rowBody: { flex: 1, minWidth: 0 },
  serverTitleRow: { flexDirection: 'row', alignItems: 'center', gap: 6 },
  rowTitle: { fontSize: 14.5, fontWeight: '600', flexShrink: 1 },
  badge: { borderRadius: RADIUS.pill, paddingHorizontal: 7, paddingVertical: 2 },
  mono: { fontFamily: MONO_FONT, fontSize: 11.5, marginTop: 2 },
  serverActions: { flexDirection: 'row', alignItems: 'center', gap: 10 },
  addServerBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 6,
    height: 40,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    marginTop: 4,
  },
  addServerText: { fontSize: 13.5, fontWeight: '600' },
  noteCard: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 14,
    paddingVertical: 12,
  },
  noteText: { flex: 1, fontSize: 12.5, lineHeight: 18 },
  logoutBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 8,
    height: 46,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
  },
});
