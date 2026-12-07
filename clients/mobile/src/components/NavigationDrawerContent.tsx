import React, { useMemo } from 'react';
import {
  ActivityIndicator,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import {
  AlertCircle,
  ChevronRight,
  MessageCircle,
  MessagesSquare,
  Monitor,
  Plus,
  Server,
  Settings,
} from 'lucide-react-native';
import { formatMsg } from '@nex/shared';
import { useMobileStore } from '@/store/useMobileStore';
import { RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

export function NavigationDrawerContent({
  onSelectSession,
  onOpenAllChats,
  onOpenRunners,
  onOpenServers,
  onOpenSettings,
  onNewChat,
}: {
  onSelectSession: (sessionId: string) => void;
  onOpenAllChats: () => void;
  onOpenRunners: () => void;
  onOpenServers: () => void;
  onOpenSettings: () => void;
  onNewChat: () => void;
}) {
  const colors = useTheme();
  const locale = useMobileStore((s) => s.locale);
  const sessions = useMobileStore((s) => s.sessions);
  const activeSessionId = useMobileStore((s) => s.activeSessionId);
  const streams = useMobileStore((s) => s.streams);
  const unreadSessionIds = useMobileStore((s) => s.unreadSessionIds);
  const errorSessionIds = useMobileStore((s) => s.errorSessionIds);
  const runners = useMobileStore((s) => s.runners);
  const serverUrl = useMobileStore((s) => s.serverUrl);
  const savedServers = useMobileStore((s) => s.savedServers);
  const connected = useMobileStore((s) => s.connected);

  const onlineRunnerCount = useMemo(
    () => runners.filter((r) => r.status === 'online').length,
    [runners],
  );

  const currentServerName = useMemo(() => {
    const matched = savedServers.find((srv) => srv.url === serverUrl);
    if (matched?.name) return matched.name;
    try {
      return new URL(serverUrl).host;
    } catch {
      return serverUrl;
    }
  }, [savedServers, serverUrl]);

  const recentSessions = useMemo(
    () =>
      [...sessions]
        .sort((a, b) => (b.updated_at || 0) - (a.updated_at || 0))
        .slice(0, 8),
    [sessions],
  );

  return (
    <SafeAreaView
      style={[styles.safe, { backgroundColor: colors.background }]}
      edges={['top', 'bottom', 'left']}
    >
      {/* Brand header */}
      <View style={styles.brandRow}>
        <Text style={[styles.brandText, { color: colors.foreground }]}>Nex</Text>
        <View
          style={[
            styles.statusDot,
            { backgroundColor: connected ? colors.success : colors.warning },
          ]}
        />
      </View>

      <ScrollView
        style={styles.scroll}
        contentContainerStyle={styles.scrollContent}
        showsVerticalScrollIndicator={false}
      >
        {/* Primary navigation items (Claude iOS style) */}
        <View style={styles.navList}>
          <Pressable
            onPress={onOpenAllChats}
            style={({ pressed }) => [
              styles.navRow,
              pressed && { backgroundColor: colors.surface },
            ]}
          >
            <MessagesSquare size={20} color={colors.foregroundSubtle} strokeWidth={1.8} />
            <Text style={[styles.navLabel, { color: colors.foreground }]}>
              {formatMsg(locale, 'mobile.drawer.chats')}
            </Text>
            {sessions.length > 0 && (
              <Text style={[styles.navMeta, { color: colors.foregroundSubtlest }]}>
                {sessions.length}
              </Text>
            )}
          </Pressable>

          <Pressable
            onPress={onOpenRunners}
            style={({ pressed }) => [
              styles.navRow,
              pressed && { backgroundColor: colors.surface },
            ]}
          >
            <Monitor size={20} color={colors.foregroundSubtle} strokeWidth={1.8} />
            <Text style={[styles.navLabel, { color: colors.foreground }]}>
              {formatMsg(locale, 'mobile.drawer.runners')}
            </Text>
            {onlineRunnerCount > 0 && (
              <Text style={[styles.navMeta, { color: colors.success }]}>
                {formatMsg(locale, 'mobile.drawer.onlineCount', { count: onlineRunnerCount })}
              </Text>
            )}
          </Pressable>

          <Pressable
            onPress={onOpenServers}
            style={({ pressed }) => [
              styles.navRow,
              pressed && { backgroundColor: colors.surface },
            ]}
          >
            <Server size={20} color={colors.foregroundSubtle} strokeWidth={1.8} />
            <Text style={[styles.navLabel, { color: colors.foreground }]}>
              {formatMsg(locale, 'mobile.drawer.servers')}
            </Text>
            {Boolean(currentServerName) && (
              <Text
                numberOfLines={1}
                style={[styles.navMeta, styles.navMetaEllipsis, { color: colors.foregroundSubtlest }]}
              >
                {currentServerName}
              </Text>
            )}
          </Pressable>
        </View>

        {/* Recent sessions section */}
        <Text style={[styles.sectionTitle, { color: colors.foregroundSubtlest }]}>
          {formatMsg(locale, 'mobile.drawer.recent')}
        </Text>

        <View style={styles.recentList}>
          {recentSessions.map((sess) => {
            const active = sess.id === activeSessionId;
            const sessStream = streams[sess.id];
            const isRunning = sess.status === 'running' || Boolean(sessStream?.running);
            const hasError =
              !isRunning &&
              (sess.status === 'error' || Boolean(errorSessionIds[sess.id]) || Boolean(sessStream?.lastError));
            const isUnread = !active && Boolean(unreadSessionIds[sess.id]);
            return (
              <Pressable
                key={sess.id}
                onPress={() => onSelectSession(sess.id)}
                style={({ pressed }) => [
                  styles.recentRow,
                  active && { backgroundColor: colors.surfaceElevated },
                  !active && pressed && { backgroundColor: colors.surface },
                ]}
              >
                {isRunning ? (
                  <ActivityIndicator size="small" color={colors.brandBlue} style={styles.recentSpinner} />
                ) : hasError ? (
                  <AlertCircle size={17} color={colors.destructive} strokeWidth={1.9} />
                ) : (
                  <MessageCircle
                    size={17}
                    color={active || isUnread ? colors.foreground : colors.foregroundSubtle}
                    strokeWidth={1.8}
                  />
                )}
                <Text
                  numberOfLines={1}
                  style={[
                    styles.recentTitle,
                    {
                      color: hasError
                        ? colors.destructive
                        : active || isUnread
                          ? colors.foreground
                          : colors.foregroundSubtle,
                      fontWeight: active || isUnread ? '600' : '400',
                    },
                  ]}
                >
                  {sess.title || formatMsg(locale, 'mobile.sessions.untitled')}
                </Text>
                {isUnread && !isRunning && !hasError && (
                  <View style={[styles.unreadDot, { backgroundColor: colors.brandBlue }]} />
                )}
              </Pressable>
            );
          })}

          <Pressable
            onPress={onOpenAllChats}
            style={({ pressed }) => [
              styles.allChatsRow,
              pressed && { opacity: 0.7 },
            ]}
          >
            <Text style={[styles.allChatsText, { color: colors.foregroundSubtle }]}>
              {formatMsg(locale, 'mobile.drawer.allChats')}
            </Text>
            <ChevronRight size={15} color={colors.foregroundSubtle} />
          </Pressable>
        </View>
      </ScrollView>

      {/* Bottom anchored bar: Settings circle (left) + New Chat pill (right) */}
      <View style={styles.footer}>
        <Pressable
          onPress={onOpenSettings}
          accessibilityLabel={formatMsg(locale, 'mobile.settings.title')}
          style={({ pressed }) => [
            styles.settingsCircle,
            {
              backgroundColor: colors.surfaceElevated,
              borderColor: colors.borderStrong,
              opacity: pressed ? 0.8 : 1,
            },
          ]}
        >
          <Settings size={20} color={colors.foreground} strokeWidth={1.8} />
        </Pressable>

        <Pressable
          onPress={onNewChat}
          style={({ pressed }) => [
            styles.newChatPill,
            {
              backgroundColor: colors.primary,
              opacity: pressed ? 0.86 : 1,
            },
          ]}
        >
          <Plus size={18} color={colors.primaryForeground} strokeWidth={2.2} />
          <Text style={[styles.newChatText, { color: colors.primaryForeground }]}>
            {formatMsg(locale, 'mobile.drawer.newChat')}
          </Text>
        </Pressable>
      </View>
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safe: {
    flex: 1,
  },
  brandRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 22,
    paddingTop: 12,
    paddingBottom: 16,
  },
  brandText: {
    fontSize: 28,
    fontWeight: '700',
    letterSpacing: -0.6,
  },
  statusDot: {
    width: 8,
    height: 8,
    borderRadius: 4,
    marginTop: 4,
  },
  scroll: {
    flex: 1,
  },
  scrollContent: {
    paddingHorizontal: 14,
    paddingBottom: 20,
  },
  navList: {
    gap: 2,
    marginBottom: 22,
  },
  navRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 14,
    paddingHorizontal: 10,
    paddingVertical: 12,
    borderRadius: RADIUS.md,
  },
  navLabel: {
    fontSize: 16.5,
    fontWeight: '500',
    flex: 1,
  },
  navMeta: {
    fontSize: 12.5,
    fontWeight: '500',
  },
  navMetaEllipsis: {
    maxWidth: 100,
  },
  sectionTitle: {
    fontSize: 13,
    fontWeight: '500',
    paddingHorizontal: 10,
    marginBottom: 8,
  },
  recentList: {
    gap: 2,
  },
  recentRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 12,
    paddingHorizontal: 10,
    paddingVertical: 11,
    borderRadius: RADIUS.md,
  },
  recentTitle: {
    fontSize: 15.5,
    flex: 1,
  },
  recentSpinner: {
    width: 17,
    height: 17,
    transform: [{ scale: 0.72 }],
  },
  unreadDot: {
    width: 7,
    height: 7,
    borderRadius: 4,
    marginLeft: 4,
  },
  allChatsRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: 10,
    paddingVertical: 12,
    marginTop: 2,
  },
  allChatsText: {
    fontSize: 15,
    fontWeight: '500',
  },
  footer: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 12,
    paddingHorizontal: 18,
    paddingTop: 12,
    paddingBottom: 12,
  },
  settingsCircle: {
    width: 44,
    height: 44,
    borderRadius: 22,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  newChatPill: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 6,
    height: 44,
    paddingHorizontal: 20,
    borderRadius: 22,
  },
  newChatText: {
    fontSize: 15.5,
    fontWeight: '600',
  },
});
