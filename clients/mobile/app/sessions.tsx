import React, { useMemo, useState } from 'react';
import {
  Pressable,
  RefreshControl,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';
import { Monitor, Plus, Search, X } from 'lucide-react-native';
import { formatRelativeTimeShort } from '@nex/shared';
import { useMobileStore } from '@/store/useMobileStore';
import { RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

export default function SessionsScreen() {
  const colors = useTheme();
  const router = useRouter();
  const locale = useMobileStore((s) => s.locale);
  const runners = useMobileStore((s) => s.runners);
  const sessions = useMobileStore((s) => s.sessions);
  const activeSessionId = useMobileStore((s) => s.activeSessionId);
  const refreshAll = useMobileStore((s) => s.refreshAll);
  const selectSession = useMobileStore((s) => s.selectSession);
  const startNewChat = useMobileStore((s) => s.startNewChat);

  const [query, setQuery] = useState('');
  const [refreshing, setRefreshing] = useState(false);

  const runnerMap = useMemo(() => new Map(runners.map((r) => [r.id, r])), [runners]);

  const grouped = useMemo(() => {
    const q = query.trim().toLowerCase();
    const filtered = sessions
      .filter((s) => !s.archived_at)
      .filter((s) => !q || (s.title || '').toLowerCase().includes(q) || (s.workspace_path || '').toLowerCase().includes(q))
      .sort((a, b) => (b.updated_at || 0) - (a.updated_at || 0));

    const map = new Map<string, typeof filtered>();
    for (const s of filtered) {
      const key = s.runner_id || '__unknown__';
      if (!map.has(key)) map.set(key, []);
      map.get(key)!.push(s);
    }
    return Array.from(map.entries());
  }, [sessions, query]);

  const handleRefresh = async () => {
    setRefreshing(true);
    await refreshAll();
    setRefreshing(false);
  };

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: colors.background }]}>
      <View style={[styles.header, { borderBottomColor: colors.border }]}>
        <Text style={[styles.title, { color: colors.foreground }]}>Sessions</Text>
        <View style={styles.headerRight}>
          <Pressable
            onPress={() => {
              startNewChat();
              router.back();
            }}
            style={[styles.newBtn, { backgroundColor: colors.primary }]}
          >
            <Plus size={14} color={colors.primaryForeground} />
            <Text style={[styles.newBtnText, { color: colors.primaryForeground }]}>New</Text>
          </Pressable>
          <Pressable onPress={() => router.back()} hitSlop={10} style={styles.closeBtn}>
            <X size={20} color={colors.foregroundSubtle} />
          </Pressable>
        </View>
      </View>

      <View style={styles.searchWrap}>
        <View style={[styles.searchBox, { backgroundColor: colors.input, borderColor: colors.border }]}>
          <Search size={15} color={colors.foregroundSubtlest} />
          <TextInput
            value={query}
            onChangeText={setQuery}
            placeholder="Search sessions or workspace…"
            placeholderTextColor={colors.foregroundSubtlest}
            style={[styles.searchInput, { color: colors.foreground }]}
          />
        </View>
      </View>

      <ScrollView
        contentContainerStyle={styles.content}
        refreshControl={<RefreshControl refreshing={refreshing} onRefresh={() => void handleRefresh()} />}
      >
        {grouped.length === 0 ? (
          <Text style={[styles.empty, { color: colors.foregroundSubtlest }]}>No sessions yet</Text>
        ) : (
          grouped.map(([runnerId, list]) => {
            const runner = runnerMap.get(runnerId);
            return (
              <View key={runnerId} style={styles.group}>
                <View style={styles.groupHead}>
                  <Monitor
                    size={13}
                    color={runner?.status === 'online' ? colors.success : colors.foregroundSubtlest}
                  />
                  <Text style={[styles.groupTitle, { color: colors.foregroundSubtle }]}>
                    {runner?.name || runnerId}
                  </Text>
                  {runner && (
                    <Text style={[styles.groupMeta, { color: colors.foregroundSubtlest }]}>
                      {runner.os}/{runner.arch}
                    </Text>
                  )}
                </View>

                <View style={[styles.groupCard, { backgroundColor: colors.card, borderColor: colors.border }]}>
                  {list.map((sess, idx) => {
                    const active = sess.id === activeSessionId;
                    const wsLeaf = (sess.workspace_path || '').split(/[\\/]/).filter(Boolean).pop() || '';
                    return (
                      <Pressable
                        key={sess.id}
                        onPress={() => {
                          void selectSession(sess.id);
                          router.back();
                        }}
                        style={[
                          styles.sessRow,
                          idx > 0 && { borderTopWidth: StyleSheet.hairlineWidth, borderTopColor: colors.border },
                          active && { backgroundColor: colors.cardSelected },
                        ]}
                      >
                        <View style={styles.sessBody}>
                          <Text numberOfLines={1} style={[styles.sessTitle, { color: colors.foreground }]}>
                            {sess.title || 'Untitled session'}
                          </Text>
                          <Text numberOfLines={1} style={[styles.sessSub, { color: colors.foregroundSubtlest }]}>
                            {wsLeaf ? `${wsLeaf} · ` : ''}
                            {sess.updated_at ? formatRelativeTimeShort(sess.updated_at, locale) : ''}
                          </Text>
                        </View>
                        {sess.status === 'running' && (
                          <View style={[styles.runningDot, { backgroundColor: colors.brandBlue }]} />
                        )}
                      </Pressable>
                    );
                  })}
                </View>
              </View>
            );
          })
        )}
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
    paddingVertical: 12,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  title: {
    fontSize: 18,
    fontWeight: '700',
  },
  headerRight: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
  },
  newBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: 10,
    paddingVertical: 6,
    borderRadius: RADIUS.pill,
  },
  newBtnText: {
    fontSize: 12.5,
    fontWeight: '600',
  },
  closeBtn: { padding: 4 },
  searchWrap: {
    paddingHorizontal: SPACING.lg,
    paddingTop: SPACING.md,
  },
  searchBox: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    height: 38,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 10,
  },
  searchInput: {
    flex: 1,
    fontSize: 14,
  },
  content: {
    padding: SPACING.lg,
    gap: 18,
  },
  empty: {
    textAlign: 'center',
    marginTop: 48,
    fontSize: 14,
  },
  group: { gap: 6 },
  groupHead: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 4,
  },
  groupTitle: {
    fontSize: 12.5,
    fontWeight: '600',
  },
  groupMeta: {
    fontSize: 11.5,
  },
  groupCard: {
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    overflow: 'hidden',
  },
  sessRow: {
    flexDirection: 'row',
    alignItems: 'center',
    paddingHorizontal: 14,
    paddingVertical: 11,
    gap: 10,
  },
  sessBody: {
    flex: 1,
    minWidth: 0,
  },
  sessTitle: {
    fontSize: 14.5,
    fontWeight: '500',
  },
  sessSub: {
    fontSize: 12,
    marginTop: 2,
  },
  runningDot: {
    width: 8,
    height: 8,
    borderRadius: 4,
  },
});
