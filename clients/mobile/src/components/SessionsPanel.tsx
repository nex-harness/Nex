import React, { useMemo, useState } from 'react';
import {
  ActivityIndicator,
  Pressable,
  RefreshControl,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import { AlertCircle, ChevronLeft, ChevronRight, Clock, Monitor, Plus, Search, X } from 'lucide-react-native';
import { formatMsg, formatRelativeTimeShort, type SessionRecord } from '@nex/shared';
import { useMobileStore, workspaceLeaf } from '@/store/useMobileStore';
import { RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

type SessionsViewMode = 'recent' | 'by_runner';

/**
 * Reusable Sessions panel rendered either as a full modal on iPhone / portrait
 * or as a permanent left sidebar in iPad / tablet landscape split view.
 */
export function SessionsPanel({
  mode = 'page',
  onClose,
  onSelected,
}: {
  mode?: 'page' | 'modal' | 'sidebar';
  onClose?: () => void;
  onSelected?: () => void;
}) {
  const colors = useTheme();
  const locale = useMobileStore((s) => s.locale);
  const runners = useMobileStore((s) => s.runners);
  const sessions = useMobileStore((s) => s.sessions);
  const activeSessionId = useMobileStore((s) => s.activeSessionId);
  const streams = useMobileStore((s) => s.streams);
  const unreadSessionIds = useMobileStore((s) => s.unreadSessionIds);
  const errorSessionIds = useMobileStore((s) => s.errorSessionIds);
  const refreshAll = useMobileStore((s) => s.refreshAll);
  const selectSession = useMobileStore((s) => s.selectSession);
  const startNewChat = useMobileStore((s) => s.startNewChat);

  const [viewMode, setViewMode] = useState<SessionsViewMode>('recent');
  const [collapsedRunners, setCollapsedRunners] = useState<Record<string, boolean>>({});
  const [query, setQuery] = useState('');
  const [refreshing, setRefreshing] = useState(false);

  const runnerMap = useMemo(() => new Map(runners.map((r) => [r.id, r])), [runners]);

  const filteredSessions = useMemo(() => {
    const q = query.trim().toLowerCase();
    return sessions
      .filter((s) => !s.archived_at)
      .filter(
        (s) =>
          !q ||
          (s.title || '').toLowerCase().includes(q) ||
          (s.workspace_path || '').toLowerCase().includes(q) ||
          (runnerMap.get(s.runner_id)?.name || '').toLowerCase().includes(q),
      )
      .sort((a, b) => (b.updated_at || 0) - (a.updated_at || 0));
  }, [sessions, query, runnerMap]);

  const groupedByRunner = useMemo(() => {
    const map = new Map<string, SessionRecord[]>();
    for (const s of filteredSessions) {
      const key = s.runner_id || '__unknown__';
      if (!map.has(key)) map.set(key, []);
      map.get(key)!.push(s);
    }
    return Array.from(map.entries()).sort(([idA, listA], [idB, listB]) => {
      const rA = runnerMap.get(idA);
      const rB = runnerMap.get(idB);
      const onA = rA?.status === 'online' ? 0 : 1;
      const onB = rB?.status === 'online' ? 0 : 1;
      if (onA !== onB) return onA - onB;
      return (listB[0]?.updated_at || 0) - (listA[0]?.updated_at || 0);
    });
  }, [filteredSessions, runnerMap]);

  const toggleRunnerGroup = (runnerId: string) => {
    setCollapsedRunners((prev) => ({ ...prev, [runnerId]: !prev[runnerId] }));
  };

  const handleRefresh = async () => {
    setRefreshing(true);
    await refreshAll();
    setRefreshing(false);
  };

  const renderSessionRow = (sess: SessionRecord, idx: number, showRunnerTag: boolean) => {
    const active = sess.id === activeSessionId;
    const ws = workspaceLeaf(sess.workspace_path);
    const runner = runnerMap.get(sess.runner_id);
    const runnerName = runner?.name || sess.runner_id;
    const sessStream = streams[sess.id];
    const isRunning = sess.status === 'running' || Boolean(sessStream?.running);
    const hasError =
      !isRunning &&
      (sess.status === 'error' || Boolean(errorSessionIds[sess.id]) || Boolean(sessStream?.lastError));
    const isUnread = !active && Boolean(unreadSessionIds[sess.id]);
    return (
      <Pressable
        key={sess.id}
        onPress={() => {
          void selectSession(sess.id);
          onSelected?.();
        }}
        style={[
          styles.sessRow,
          idx > 0 && { borderTopWidth: StyleSheet.hairlineWidth, borderTopColor: colors.border },
          active && { backgroundColor: colors.cardSelected },
        ]}
      >
        <View style={styles.sessBody}>
          <View style={styles.sessTitleRow}>
            <Text
              numberOfLines={1}
              style={[
                styles.sessTitle,
                {
                  color: hasError ? colors.destructive : colors.foreground,
                  fontWeight: isUnread || active ? '600' : '500',
                },
              ]}
            >
              {sess.title || formatMsg(locale, 'mobile.sessions.untitled')}
            </Text>
          </View>
          <View style={styles.sessMetaRow}>
            {showRunnerTag && Boolean(runnerName) && (
              <View style={[styles.runnerTag, { backgroundColor: colors.surface, borderColor: colors.border }]}>
                <View
                  style={[
                    styles.statusDot,
                    { backgroundColor: runner?.status === 'online' ? colors.success : colors.foregroundSubtlest },
                  ]}
                />
                <Text numberOfLines={1} style={[styles.runnerTagText, { color: colors.foregroundSubtle }]}>
                  {runnerName}
                </Text>
              </View>
            )}
            <Text numberOfLines={1} style={[styles.sessSub, { color: colors.foregroundSubtlest }]}>
              {ws ? `${ws} · ` : ''}
              {sess.updated_at ? formatRelativeTimeShort(sess.updated_at, locale) : ''}
            </Text>
          </View>
        </View>
        <View style={styles.sessStatusWrap}>
          {isRunning ? (
            <View style={[styles.statusBadge, { backgroundColor: colors.surface, borderColor: colors.border }]}>
              <ActivityIndicator size="small" color={colors.brandBlue} style={styles.miniSpinner} />
              <Text style={[styles.statusBadgeText, { color: colors.brandBlue }]}>
                {formatMsg(locale, 'mobile.sessions.statusRunning')}
              </Text>
            </View>
          ) : hasError ? (
            <View style={[styles.statusBadge, { backgroundColor: colors.destructiveSurface, borderColor: colors.destructive }]}>
              <AlertCircle size={12} color={colors.destructive} />
              <Text style={[styles.statusBadgeText, { color: colors.destructive }]}>
                {formatMsg(locale, 'mobile.sessions.statusError')}
              </Text>
            </View>
          ) : isUnread ? (
            <View style={[styles.runningDot, { backgroundColor: colors.brandBlue }]} />
          ) : null}
        </View>
      </Pressable>
    );
  };

  const isSidebar = mode === 'sidebar';
  const isPage = mode === 'page';

  return (
    <View style={[styles.root, { backgroundColor: isSidebar ? colors.sidebar : colors.background }]}>
      <View
        style={[
          styles.header,
          isSidebar && styles.sidebarHeader,
          { borderBottomColor: colors.border },
        ]}
      >
        <View style={styles.headerLeft}>
          {isPage && onClose && (
            <Pressable onPress={onClose} hitSlop={10} style={styles.backBtn}>
              <ChevronLeft size={22} color={colors.foreground} />
            </Pressable>
          )}
          <Text style={[styles.title, isSidebar && styles.sidebarTitle, { color: colors.foreground }]}>
            {formatMsg(locale, 'mobile.sessions.title')}
          </Text>
        </View>
        <View style={styles.headerRight}>
          <Pressable
            onPress={() => {
              startNewChat();
              onSelected?.();
            }}
            style={[styles.newBtn, { backgroundColor: colors.primary }]}
          >
            <Plus size={14} color={colors.primaryForeground} />
            <Text style={[styles.newBtnText, { color: colors.primaryForeground }]}>
              {formatMsg(locale, 'mobile.sessions.new')}
            </Text>
          </Pressable>
          {mode === 'modal' && onClose && (
            <Pressable onPress={onClose} hitSlop={10} style={styles.closeBtn}>
              <X size={20} color={colors.foregroundSubtle} />
            </Pressable>
          )}
        </View>
      </View>

      <View style={[styles.controlsWrap, isSidebar && styles.sidebarControls]}>
        <View style={[styles.modeSwitch, { backgroundColor: colors.surface, borderColor: colors.border }]}>
          <Pressable
            onPress={() => setViewMode('recent')}
            testID="sessions-tab-recent"
            style={[
              styles.modeTab,
              viewMode === 'recent' && { backgroundColor: colors.card, borderColor: colors.border },
            ]}
          >
            <Clock
              size={13}
              color={viewMode === 'recent' ? colors.foreground : colors.foregroundSubtlest}
            />
            <Text
              style={[
                styles.modeTabText,
                { color: viewMode === 'recent' ? colors.foreground : colors.foregroundSubtle },
              ]}
            >
              {formatMsg(locale, 'mobile.sessions.tabRecent')}
            </Text>
          </Pressable>
          <Pressable
            onPress={() => setViewMode('by_runner')}
            testID="sessions-tab-runner"
            style={[
              styles.modeTab,
              viewMode === 'by_runner' && { backgroundColor: colors.card, borderColor: colors.border },
            ]}
          >
            <Monitor
              size={13}
              color={viewMode === 'by_runner' ? colors.foreground : colors.foregroundSubtlest}
            />
            <Text
              style={[
                styles.modeTabText,
                { color: viewMode === 'by_runner' ? colors.foreground : colors.foregroundSubtle },
              ]}
            >
              {formatMsg(locale, 'mobile.sessions.tabByRunner')}
            </Text>
          </Pressable>
        </View>

        <View style={[styles.searchBox, { backgroundColor: colors.input, borderColor: colors.border }]}>
          <Search size={15} color={colors.foregroundSubtlest} />
          <TextInput
            value={query}
            onChangeText={setQuery}
            placeholder={formatMsg(locale, 'mobile.sessions.searchPlaceholder')}
            placeholderTextColor={colors.foregroundSubtlest}
            style={[styles.searchInput, { color: colors.foreground }]}
          />
        </View>
      </View>

      <ScrollView
        contentContainerStyle={[styles.content, isSidebar && styles.sidebarContent]}
        refreshControl={<RefreshControl refreshing={refreshing} onRefresh={() => void handleRefresh()} />}
      >
        {filteredSessions.length === 0 ? (
          <Text style={[styles.empty, { color: colors.foregroundSubtlest }]}>
            {formatMsg(locale, 'mobile.sessions.empty')}
          </Text>
        ) : viewMode === 'recent' ? (
          <View style={[styles.groupCard, { backgroundColor: colors.card, borderColor: colors.border }]}>
            {filteredSessions.map((sess, idx) => renderSessionRow(sess, idx, true))}
          </View>
        ) : (
          groupedByRunner.map(([runnerId, list]) => {
            const runner = runnerMap.get(runnerId);
            const collapsed = Boolean(collapsedRunners[runnerId]);
            const label =
              runner?.name ||
              (runnerId === '__unknown__'
                ? formatMsg(locale, 'mobile.sessions.unknownRunner')
                : runnerId);
            return (
              <View key={runnerId} style={styles.group}>
                <Pressable
                  onPress={() => toggleRunnerGroup(runnerId)}
                  testID={`sessions-runner-toggle-${runnerId}`}
                  style={styles.groupHead}
                >
                  <ChevronRight
                    size={15}
                    color={colors.foregroundSubtlest}
                    style={!collapsed ? styles.chevronOpen : undefined}
                  />
                  <Monitor
                    size={13}
                    color={runner?.status === 'online' ? colors.success : colors.foregroundSubtlest}
                  />
                  <Text numberOfLines={1} style={[styles.groupTitle, { color: colors.foreground }]}>
                    {label}
                  </Text>
                  {runner && !isSidebar && (
                    <Text style={[styles.groupMeta, { color: colors.foregroundSubtlest }]}>
                      {runner.os}/{runner.arch}
                    </Text>
                  )}
                  <View style={styles.flexSpacer} />
                  <Text style={[styles.countText, { color: colors.foregroundSubtlest }]}>
                    {formatMsg(locale, 'mobile.sessions.count', { count: list.length })}
                  </Text>
                  {runnerId !== '__unknown__' && (
                    <Pressable
                      onPress={(e) => {
                        e.stopPropagation();
                        startNewChat(runnerId);
                        onSelected?.();
                      }}
                      hitSlop={8}
                      style={[styles.groupNewBtn, { backgroundColor: colors.surface, borderColor: colors.border }]}
                    >
                      <Plus size={12} color={colors.foregroundSubtle} />
                    </Pressable>
                  )}
                </Pressable>

                {!collapsed && (
                  <View style={[styles.groupCard, { backgroundColor: colors.card, borderColor: colors.border }]}>
                    {list.map((sess, idx) => renderSessionRow(sess, idx, false))}
                  </View>
                )}
              </View>
            );
          })
        )}
      </ScrollView>
    </View>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1 },
  header: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: SPACING.lg,
    paddingVertical: 12,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  sidebarHeader: {
    height: 52,
    paddingHorizontal: SPACING.md,
    paddingVertical: 0,
  },
  title: {
    fontSize: 18,
    fontWeight: '700',
  },
  sidebarTitle: {
    fontSize: 15.5,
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
  headerLeft: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
  },
  backBtn: {
    width: 32,
    height: 32,
    alignItems: 'center',
    justifyContent: 'center',
    marginLeft: -8,
  },
  controlsWrap: {
    paddingHorizontal: SPACING.lg,
    paddingTop: SPACING.md,
    gap: 10,
  },
  sidebarControls: {
    paddingHorizontal: SPACING.md,
    paddingTop: SPACING.sm,
    gap: 8,
  },
  modeSwitch: {
    flexDirection: 'row',
    padding: 3,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    gap: 4,
  },
  modeTab: {
    flex: 1,
    height: 32,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    borderColor: 'transparent',
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 6,
  },
  modeTabText: {
    fontSize: 13,
    fontWeight: '600',
  },
  searchBox: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    height: 36,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 10,
  },
  searchInput: {
    flex: 1,
    fontSize: 13.5,
  },
  content: {
    padding: SPACING.lg,
    gap: 14,
  },
  sidebarContent: {
    padding: SPACING.md,
    gap: 10,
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
    paddingVertical: 4,
  },
  chevronOpen: {
    transform: [{ rotate: '90deg' }],
  },
  groupTitle: {
    fontSize: 13,
    fontWeight: '600',
    flexShrink: 1,
  },
  groupMeta: {
    fontSize: 11.5,
  },
  flexSpacer: { flex: 1 },
  countText: {
    fontSize: 11.5,
  },
  groupNewBtn: {
    width: 24,
    height: 24,
    borderRadius: 12,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
    marginLeft: 4,
  },
  groupCard: {
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    overflow: 'hidden',
  },
  sessRow: {
    flexDirection: 'row',
    alignItems: 'center',
    paddingHorizontal: 12,
    paddingVertical: 10,
    gap: 8,
  },
  sessBody: {
    flex: 1,
    minWidth: 0,
    gap: 3,
  },
  sessTitleRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
  },
  sessTitle: {
    fontSize: 14,
    fontWeight: '500',
    flex: 1,
  },
  sessStatusWrap: {
    flexDirection: 'row',
    alignItems: 'center',
    marginLeft: 4,
  },
  statusBadge: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: 7,
    paddingVertical: 3,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
  },
  statusBadgeText: {
    fontSize: 11,
    fontWeight: '600',
  },
  miniSpinner: {
    width: 12,
    height: 12,
    transform: [{ scale: 0.65 }],
  },
  sessMetaRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
  },
  runnerTag: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: 6,
    paddingVertical: 1.5,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
    maxWidth: 100,
  },
  statusDot: {
    width: 6,
    height: 6,
    borderRadius: 3,
  },
  runnerTagText: {
    fontSize: 10.5,
    fontWeight: '500',
  },
  sessSub: {
    flex: 1,
    fontSize: 11.5,
  },
  runningDot: {
    width: 8,
    height: 8,
    borderRadius: 4,
  },
});
