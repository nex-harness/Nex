import React, { useEffect, useMemo, useState } from 'react';
import {
  ActivityIndicator,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';
import {
  ArrowLeft,
  Check,
  ChevronLeft,
  ChevronRight,
  Folder,
  FolderOpen,
  Monitor,
  Plus,
} from 'lucide-react-native';
import { formatMsg, type RunnerRecord } from '@nex/shared';
import { useMobileStore } from '@/store/useMobileStore';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';
import { useResponsiveLayout } from '@/theme/useResponsiveLayout';

function leafName(path: string): string {
  const clean = path.replace(/[\\/]+$/, '');
  const parts = clean.split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] || clean || '/';
}

export default function RunnersScreen() {
  const colors = useTheme();
  const layout = useResponsiveLayout();
  const router = useRouter();
  const locale = useMobileStore((s) => s.locale);
  const runners = useMobileStore((s) => s.runners);
  const selectedRunnerId = useMobileStore((s) => s.selectedRunnerId);
  const selectedWorkspacePath = useMobileStore((s) => s.selectedWorkspacePath);
  const recentWorkspaces = useMobileStore((s) => s.recentWorkspaces);
  const selectRunner = useMobileStore((s) => s.selectRunner);
  const selectWorkspace = useMobileStore((s) => s.selectWorkspace);
  const startNewChat = useMobileStore((s) => s.startNewChat);
  const browseRunnerDirs = useMobileStore((s) => s.browseRunnerDirs);
  const refreshAll = useMobileStore((s) => s.refreshAll);

  const [draftRunnerId, setDraftRunnerId] = useState(selectedRunnerId);
  const [draftPath, setDraftPath] = useState(selectedWorkspacePath);
  const [browsing, setBrowsing] = useState(false);
  const [browseLoading, setBrowseLoading] = useState(false);
  const [browsePath, setBrowsePath] = useState('');
  const [browseParent, setBrowseParent] = useState('');
  const [browseDirs, setBrowseDirs] = useState<Array<{ name: string; path: string }>>([]);
  const [browseError, setBrowseError] = useState('');

  useEffect(() => {
    void refreshAll();
  }, [refreshAll]);

  const sortedRunners = useMemo(
    () =>
      [...runners].sort((a, b) => {
        if (a.status === 'online' && b.status !== 'online') return -1;
        if (a.status !== 'online' && b.status === 'online') return 1;
        return (a.name || a.id).localeCompare(b.name || b.id);
      }),
    [runners],
  );

  const currentRunner = useMemo(
    () => sortedRunners.find((r) => r.id === draftRunnerId) || sortedRunners[0] || null,
    [sortedRunners, draftRunnerId],
  );

  useEffect(() => {
    if (!draftRunnerId && currentRunner) {
      setDraftRunnerId(currentRunner.id);
      if (!draftPath) {
        setDraftPath(currentRunner.workspace_default || '');
      }
    }
  }, [draftRunnerId, draftPath, currentRunner]);

  const runnerRecent = useMemo(() => {
    const rid = currentRunner?.id || '';
    const list: string[] = [];
    if (currentRunner?.workspace_default) list.push(currentRunner.workspace_default);
    for (const rw of recentWorkspaces) {
      if (rw.runnerId === rid && rw.path && !list.includes(rw.path)) {
        list.push(rw.path);
      }
    }
    return list;
  }, [currentRunner, recentWorkspaces]);

  const openDir = async (runnerId: string, path: string) => {
    setBrowsing(true);
    setBrowseLoading(true);
    setBrowseError('');
    try {
      const res = await browseRunnerDirs(runnerId, path);
      if (!res) {
        setBrowseError('Unable to browse directory');
      } else {
        setBrowsePath(res.current_path);
        setBrowseParent(res.parent_path);
        setBrowseDirs(res.entries.map((e) => ({ name: e.name, path: e.path })));
        setDraftPath(res.current_path);
      }
    } catch (err) {
      setBrowseError(err instanceof Error ? err.message : String(err));
    } finally {
      setBrowseLoading(false);
    }
  };

  const handleSelectRunner = (r: RunnerRecord) => {
    setDraftRunnerId(r.id);
    setBrowsing(false);
    const nextWs =
      recentWorkspaces.find((w) => w.runnerId === r.id)?.path || r.workspace_default || '';
    setDraftPath(nextWs);
  };

  const handleApplyCurrent = () => {
    const rid = currentRunner?.id || draftRunnerId;
    if (!rid) return;
    selectRunner(rid, draftPath.trim());
    if (draftPath.trim()) {
      selectWorkspace(draftPath.trim(), rid);
    }
    router.back();
  };

  const handleNewChatHere = () => {
    const rid = currentRunner?.id || draftRunnerId;
    if (!rid) return;
    startNewChat(rid, draftPath.trim());
    router.back();
  };

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: colors.background }]}>
      <View style={[styles.header, { borderBottomColor: colors.border }]}>
        <Pressable onPress={() => router.back()} hitSlop={10} style={styles.backBtn}>
          <ChevronLeft size={22} color={colors.foreground} />
        </Pressable>
        <Text style={[styles.title, { color: colors.foreground }]}>
          {formatMsg(locale, 'mobile.runners.title')}
        </Text>
        <View style={styles.backBtn} />
      </View>

      <ScrollView
        contentContainerStyle={[styles.content, layout.isTablet && styles.tabletContent]}
      >
        {sortedRunners.length === 0 ? (
          <View style={[styles.emptyCard, { backgroundColor: colors.card, borderColor: colors.border }]}>
            <Monitor size={24} color={colors.foregroundSubtlest} />
            <Text style={{ color: colors.foregroundSubtle, fontSize: 14 }}>
              {formatMsg(locale, 'mobile.runners.empty')}
            </Text>
          </View>
        ) : (
          <>
            <View style={[styles.card, { backgroundColor: colors.card, borderColor: colors.border }]}>
              <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>
                {formatMsg(locale, 'mobile.picker.runners')}
              </Text>
              <View style={styles.list}>
                {sortedRunners.map((r) => {
                  const active = r.id === currentRunner?.id;
                  const online = r.status === 'online';
                  return (
                    <Pressable
                      key={r.id}
                      onPress={() => handleSelectRunner(r)}
                      style={[
                        styles.row,
                        {
                          backgroundColor: active ? colors.cardSelected : colors.surface,
                          borderColor: active ? colors.brandBlue : colors.border,
                        },
                      ]}
                    >
                      <Monitor size={16} color={online ? colors.success : colors.foregroundSubtlest} />
                      <View style={styles.rowBody}>
                        <Text numberOfLines={1} style={[styles.rowTitle, { color: colors.foreground }]}>
                          {r.name || r.id}
                        </Text>
                        <Text numberOfLines={1} style={[styles.rowSub, { color: colors.foregroundSubtlest }]}>
                          {[r.os, r.arch].filter(Boolean).join('/') || r.id}
                          {r.workspace_default ? ` · ${leafName(r.workspace_default)}` : ''}
                        </Text>
                      </View>
                      <View
                        style={[
                          styles.badge,
                          { backgroundColor: online ? colors.successSurface : colors.tag },
                        ]}
                      >
                        <Text
                          style={{
                            color: online ? colors.success : colors.foregroundSubtlest,
                            fontSize: 11,
                            fontWeight: '600',
                          }}
                        >
                          {formatMsg(locale, online ? 'mobile.settings.connected' : 'mobile.settings.offline')}
                        </Text>
                      </View>
                      {active && <Check size={16} color={colors.brandBlue} />}
                    </Pressable>
                  );
                })}
              </View>
            </View>

            {currentRunner && (
              <View style={[styles.card, { backgroundColor: colors.card, borderColor: colors.border }]}>
                <View style={styles.sectionHeaderRow}>
                  <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>
                    {formatMsg(locale, 'mobile.picker.workspaces')}
                  </Text>
                  {currentRunner.status === 'online' && (
                    <Pressable
                      onPress={() =>
                        browsing ? setBrowsing(false) : void openDir(currentRunner.id, draftPath)
                      }
                      style={[
                        styles.browseBtn,
                        { backgroundColor: colors.surface, borderColor: colors.border },
                      ]}
                    >
                      <FolderOpen size={13} color={colors.foreground} />
                      <Text style={{ color: colors.foreground, fontSize: 12, fontWeight: '500' }}>
                        {formatMsg(
                          locale,
                          browsing ? 'mobile.picker.recentWorkspaces' : 'mobile.picker.browseDirs',
                        )}
                      </Text>
                    </Pressable>
                  )}
                </View>

                <TextInput
                  value={draftPath}
                  onChangeText={setDraftPath}
                  placeholder={formatMsg(locale, 'mobile.picker.customPathPlaceholder')}
                  placeholderTextColor={colors.foregroundSubtlest}
                  autoCapitalize="none"
                  autoCorrect={false}
                  style={[
                    styles.pathInput,
                    {
                      backgroundColor: colors.input,
                      borderColor: colors.borderStrong,
                      color: colors.foreground,
                    },
                  ]}
                />

                {browsing ? (
                  <View style={styles.list}>
                    {Boolean(browseParent) && browseParent !== browsePath && (
                      <Pressable
                        onPress={() => void openDir(currentRunner.id, browseParent)}
                        style={[
                          styles.dirRow,
                          { backgroundColor: colors.surface, borderColor: colors.border },
                        ]}
                      >
                        <ArrowLeft size={14} color={colors.foregroundSubtle} />
                        <Text style={[styles.dirName, { color: colors.foreground }]}>
                          {formatMsg(locale, 'mobile.picker.browseBack')}
                        </Text>
                      </Pressable>
                    )}
                    {browseLoading ? (
                      <View style={styles.loadingBox}>
                        <ActivityIndicator size="small" color={colors.foregroundSubtle} />
                      </View>
                    ) : browseError ? (
                      <Text style={{ color: colors.destructive, fontSize: 12.5 }}>{browseError}</Text>
                    ) : browseDirs.length === 0 ? (
                      <Text style={{ color: colors.foregroundSubtlest, fontSize: 12.5 }}>
                        {formatMsg(locale, 'mobile.picker.emptyDirs')}
                      </Text>
                    ) : (
                      browseDirs.map((dir) => (
                        <Pressable
                          key={dir.path}
                          onPress={() => void openDir(currentRunner.id, dir.path)}
                          style={[
                            styles.dirRow,
                            { backgroundColor: colors.surface, borderColor: colors.border },
                          ]}
                        >
                          <Folder size={14} color={colors.brandBlue} />
                          <Text numberOfLines={1} style={[styles.dirName, { color: colors.foreground }]}>
                            {dir.name}
                          </Text>
                          <ChevronRight size={14} color={colors.foregroundSubtlest} />
                        </Pressable>
                      ))
                    )}
                  </View>
                ) : (
                  <View style={styles.list}>
                    {runnerRecent.map((ws) => {
                      const active = ws === draftPath;
                      return (
                        <Pressable
                          key={ws}
                          onPress={() => setDraftPath(ws)}
                          style={[
                            styles.dirRow,
                            {
                              backgroundColor: active ? colors.cardSelected : colors.surface,
                              borderColor: active ? colors.brandBlue : colors.border,
                            },
                          ]}
                        >
                          <Folder size={14} color={active ? colors.brandBlue : colors.foregroundSubtlest} />
                          <View style={styles.rowBody}>
                            <Text numberOfLines={1} style={[styles.dirName, { color: colors.foreground }]}>
                              {leafName(ws)}
                            </Text>
                            <Text numberOfLines={1} style={[styles.rowSub, { color: colors.foregroundSubtlest }]}>
                              {ws}
                            </Text>
                          </View>
                          {active && <Check size={14} color={colors.brandBlue} />}
                        </Pressable>
                      );
                    })}
                  </View>
                )}

                <View style={styles.actionRow}>
                  <Pressable
                    onPress={handleApplyCurrent}
                    style={[
                      styles.secondaryBtn,
                      { backgroundColor: colors.surface, borderColor: colors.borderStrong },
                    ]}
                  >
                    <Text style={{ color: colors.foreground, fontSize: 14, fontWeight: '600' }}>
                      {formatMsg(locale, 'mobile.runners.useWorkspace')}
                    </Text>
                  </Pressable>
                  <Pressable
                    onPress={handleNewChatHere}
                    style={[styles.primaryBtn, { backgroundColor: colors.primary }]}
                  >
                    <Plus size={16} color={colors.primaryForeground} />
                    <Text style={{ color: colors.primaryForeground, fontSize: 14, fontWeight: '600' }}>
                      {formatMsg(locale, 'mobile.runners.newChatHere')}
                    </Text>
                  </Pressable>
                </View>
              </View>
            )}
          </>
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
  content: { padding: SPACING.lg, gap: SPACING.lg, paddingBottom: 36 },
  tabletContent: { width: '100%', maxWidth: 680, alignSelf: 'center' },
  emptyCard: {
    borderRadius: RADIUS.lg,
    borderWidth: StyleSheet.hairlineWidth,
    padding: SPACING.xl,
    alignItems: 'center',
    gap: 10,
  },
  card: {
    borderRadius: RADIUS.lg,
    borderWidth: StyleSheet.hairlineWidth,
    padding: SPACING.lg,
    gap: 10,
  },
  sectionHeaderRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
  },
  sectionLabel: {
    fontSize: 12,
    fontWeight: '600',
    textTransform: 'uppercase',
    letterSpacing: 0.4,
  },
  list: { gap: 8 },
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 12,
    paddingVertical: 11,
  },
  rowBody: { flex: 1, minWidth: 0 },
  rowTitle: { fontSize: 14.5, fontWeight: '600' },
  rowSub: { fontSize: 11.5, fontFamily: MONO_FONT, marginTop: 1 },
  badge: { borderRadius: RADIUS.pill, paddingHorizontal: 8, paddingVertical: 2 },
  browseBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 10,
    paddingVertical: 5,
  },
  pathInput: {
    height: 40,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 12,
    fontSize: 13,
    fontFamily: MONO_FONT,
  },
  dirRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 9,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 11,
    paddingVertical: 10,
  },
  dirName: { flex: 1, fontSize: 13.5, fontWeight: '500' },
  loadingBox: { paddingVertical: 18, alignItems: 'center' },
  actionRow: { flexDirection: 'row', gap: 10, marginTop: 6 },
  secondaryBtn: {
    flex: 1,
    height: 42,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  primaryBtn: {
    flex: 1,
    height: 42,
    borderRadius: RADIUS.md,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 6,
  },
});
