import React, { useEffect, useMemo, useState } from 'react';
import {
  ActivityIndicator,
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import {
  ArrowLeft,
  Check,
  ChevronRight,
  Folder,
  FolderOpen,
  Monitor,
  X,
} from 'lucide-react-native';
import {
  formatMsg,
  type BrowseDirsResult,
  type LocaleCode,
  type RunnerRecord,
  type SessionRecord,
} from '@nex/shared';
import {
  normalizeWorkspacePath,
  workspaceLeaf,
  type RecentWorkspaceEntry,
} from '@/store/useMobileStore';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';
import { useResponsiveLayout } from '@/theme/useResponsiveLayout';

/**
 * Dedicated Runner + Workspace picker sheet.
 * 1. Pick target Runner (shows online/offline status + OS/arch)
 * 2. Pick a workspace on that Runner: known/recent workspaces, remote folder browser (fs_browse_dirs), or custom path
 */
export function RunnerWorkspaceSheet({
  visible,
  onClose,
  locale,
  runners,
  sessions,
  recentWorkspaces,
  selectedRunnerId,
  selectedWorkspacePath,
  onSelectRunner,
  onSelectWorkspace,
  onBrowseDirs,
}: {
  visible: boolean;
  onClose: () => void;
  locale: LocaleCode;
  runners: RunnerRecord[];
  sessions: SessionRecord[];
  recentWorkspaces: RecentWorkspaceEntry[];
  selectedRunnerId: string;
  selectedWorkspacePath: string;
  onSelectRunner: (runnerId: string) => void;
  onSelectWorkspace: (path: string, runnerId: string) => void;
  onBrowseDirs: (runnerId: string, path?: string) => Promise<BrowseDirsResult | null>;
}) {
  const colors = useTheme();
  const layout = useResponsiveLayout();
  const [draftRunnerId, setDraftRunnerId] = useState(selectedRunnerId);
  const [browsing, setBrowsing] = useState(false);
  const [loadingDirs, setLoadingDirs] = useState(false);
  const [dirResult, setDirResult] = useState<BrowseDirsResult | null>(null);
  const [customPath, setCustomPath] = useState('');

  useEffect(() => {
    if (visible) {
      setDraftRunnerId(selectedRunnerId || runners.find((r) => r.status === 'online')?.id || runners[0]?.id || '');
      setBrowsing(false);
      setDirResult(null);
      setCustomPath('');
    }
  }, [visible, selectedRunnerId, runners]);

  const draftRunner = useMemo(
    () => runners.find((r) => r.id === draftRunnerId),
    [runners, draftRunnerId],
  );

  // Known workspaces for the currently selected runner (recent -> session history -> runner default)
  const runnerWorkspaces = useMemo(() => {
    const out: string[] = [];
    const seen = new Set<string>();
    const add = (p?: string) => {
      const clean = normalizeWorkspacePath(p);
      if (!clean || seen.has(clean)) return;
      seen.add(clean);
      out.push(clean);
    };
    if (draftRunnerId === selectedRunnerId) add(selectedWorkspacePath);
    for (const rw of recentWorkspaces) {
      if (rw.runnerId === draftRunnerId) add(rw.path);
    }
    for (const s of sessions) {
      if (s.runner_id === draftRunnerId) add(s.workspace_path);
    }
    add(draftRunner?.workspace_default);
    return out;
  }, [draftRunnerId, selectedRunnerId, selectedWorkspacePath, recentWorkspaces, sessions, draftRunner]);

  const openBrowser = async (startPath?: string) => {
    if (!draftRunnerId) return;
    setBrowsing(true);
    setLoadingDirs(true);
    const res = await onBrowseDirs(draftRunnerId, startPath);
    setDirResult(res);
    setLoadingDirs(false);
  };

  const applyWorkspace = (path: string) => {
    const clean = normalizeWorkspacePath(path);
    if (!clean || !draftRunnerId) return;
    onSelectWorkspace(clean, draftRunnerId);
    onClose();
  };

  return (
    <Modal visible={visible} animationType={layout.isTablet ? 'fade' : 'slide'} transparent onRequestClose={onClose}>
      <Pressable style={[styles.backdrop, layout.isTablet && styles.tabletBackdrop]} onPress={onClose}>
        <Pressable
          onPress={() => {}}
          style={[
            styles.sheet,
            layout.isTablet && styles.tabletSheet,
            { backgroundColor: colors.panel, borderColor: colors.border },
          ]}
        >
          <View style={[styles.header, { borderBottomColor: colors.border }]}>
            <View style={styles.headerLeft}>
              {browsing && (
                <Pressable onPress={() => setBrowsing(false)} hitSlop={8} style={styles.backBtn}>
                  <ArrowLeft size={18} color={colors.foreground} />
                </Pressable>
              )}
              <Text style={[styles.title, { color: colors.foreground }]}>
                {formatMsg(locale, 'mobile.picker.runnerTitle')}
              </Text>
            </View>
            <Pressable onPress={onClose} hitSlop={8}>
              <X size={20} color={colors.foregroundSubtle} />
            </Pressable>
          </View>

          {browsing ? (
            <View style={styles.browserWrap}>
              <View style={[styles.pathBar, { backgroundColor: colors.surface, borderBottomColor: colors.border }]}>
                <Text numberOfLines={1} style={[styles.pathBarText, { color: colors.foreground }]}>
                  {dirResult?.current_path || selectedWorkspacePath || '~'}
                </Text>
                {Boolean(dirResult?.current_path) && (
                  <Pressable
                    onPress={() => applyWorkspace(dirResult!.current_path)}
                    style={[styles.useBtn, { backgroundColor: colors.primary }]}
                  >
                    <Text style={[styles.useBtnText, { color: colors.primaryForeground }]}>
                      {formatMsg(locale, 'mobile.picker.useThisFolder')}
                    </Text>
                  </Pressable>
                )}
              </View>

              {loadingDirs ? (
                <View style={styles.loadingWrap}>
                  <ActivityIndicator size="small" color={colors.foregroundSubtle} />
                  <Text style={[styles.emptyText, { color: colors.foregroundSubtlest }]}>
                    {formatMsg(locale, 'mobile.picker.loadingDirs')}
                  </Text>
                </View>
              ) : (
                <ScrollView contentContainerStyle={styles.content}>
                  {Boolean(dirResult?.parent_path && dirResult.parent_path !== dirResult.current_path) && (
                    <Pressable
                      onPress={() => void openBrowser(dirResult!.parent_path)}
                      style={[styles.row, { backgroundColor: colors.card, borderColor: colors.border }]}
                    >
                      <ArrowLeft size={15} color={colors.foregroundSubtle} />
                      <Text style={[styles.rowTitle, { color: colors.foreground }]}>
                        {formatMsg(locale, 'mobile.picker.browseBack')}
                      </Text>
                    </Pressable>
                  )}
                  {(dirResult?.entries || []).length === 0 ? (
                    <Text style={[styles.emptyText, { color: colors.foregroundSubtlest }]}>
                      {formatMsg(locale, 'mobile.picker.emptyDirs')}
                    </Text>
                  ) : (
                    (dirResult?.entries || []).map((entry) => (
                      <Pressable
                        key={entry.path}
                        onPress={() => void openBrowser(entry.path)}
                        style={[styles.row, { backgroundColor: colors.card, borderColor: colors.border }]}
                      >
                        <Folder size={15} color={colors.brandBlue} />
                        <Text numberOfLines={1} style={[styles.rowTitle, { color: colors.foreground, flex: 1 }]}>
                          {entry.name}
                        </Text>
                        <ChevronRight size={15} color={colors.foregroundSubtlest} />
                      </Pressable>
                    ))
                  )}
                </ScrollView>
              )}
            </View>
          ) : (
            <ScrollView contentContainerStyle={styles.content} keyboardShouldPersistTaps="handled">
              <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>
                {formatMsg(locale, 'mobile.picker.runners')}
              </Text>
              <View style={styles.list}>
                {runners.map((r) => {
                  const active = r.id === draftRunnerId;
                  return (
                    <Pressable
                      key={r.id}
                      onPress={() => {
                        setDraftRunnerId(r.id);
                        onSelectRunner(r.id);
                      }}
                      style={[
                        styles.row,
                        {
                          backgroundColor: active ? colors.cardSelected : colors.card,
                          borderColor: active ? colors.brandBlue : colors.border,
                        },
                      ]}
                    >
                      <Monitor
                        size={15}
                        color={r.status === 'online' ? colors.success : colors.foregroundSubtlest}
                      />
                      <View style={styles.rowBody}>
                        <Text style={[styles.rowTitle, { color: colors.foreground }]}>
                          {r.name || r.id}
                        </Text>
                        <Text style={[styles.rowSub, { color: colors.foregroundSubtlest }]}>
                          {r.os}/{r.arch} · {r.status}
                        </Text>
                      </View>
                      {active && <Check size={16} color={colors.brandBlue} />}
                    </Pressable>
                  );
                })}
              </View>

              <View style={styles.wsHeaderRow}>
                <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>
                  {formatMsg(locale, 'mobile.picker.workspaces')}
                </Text>
                {draftRunner?.status === 'online' && (
                  <Pressable
                    onPress={() => void openBrowser(selectedWorkspacePath || draftRunner?.workspace_default || '')}
                    style={[styles.browseChip, { borderColor: colors.borderStrong, backgroundColor: colors.surface }]}
                  >
                    <FolderOpen size={13} color={colors.brandBlue} />
                    <Text style={[styles.browseChipText, { color: colors.brandBlue }]}>
                      {formatMsg(locale, 'mobile.picker.browseDirs')}
                    </Text>
                  </Pressable>
                )}
              </View>

              <View style={styles.list}>
                {runnerWorkspaces.map((ws) => {
                  const active =
                    draftRunnerId === selectedRunnerId &&
                    normalizeWorkspacePath(ws) === normalizeWorkspacePath(selectedWorkspacePath);
                  return (
                    <Pressable
                      key={ws}
                      onPress={() => applyWorkspace(ws)}
                      style={[
                        styles.row,
                        {
                          backgroundColor: active ? colors.cardSelected : colors.card,
                          borderColor: active ? colors.brandBlue : colors.border,
                        },
                      ]}
                    >
                      <Folder size={15} color={colors.foregroundSubtle} />
                      <View style={styles.rowBody}>
                        <Text numberOfLines={1} style={[styles.rowTitle, { color: colors.foreground }]}>
                          {workspaceLeaf(ws)}
                        </Text>
                        <Text numberOfLines={1} style={[styles.monoSub, { color: colors.foregroundSubtlest }]}>
                          {ws}
                        </Text>
                      </View>
                      {active && <Check size={16} color={colors.brandBlue} />}
                    </Pressable>
                  );
                })}
              </View>

              <View style={styles.customRow}>
                <TextInput
                  value={customPath}
                  onChangeText={setCustomPath}
                  placeholder={formatMsg(locale, 'mobile.picker.customPathPlaceholder')}
                  placeholderTextColor={colors.foregroundSubtlest}
                  autoCapitalize="none"
                  autoCorrect={false}
                  style={[
                    styles.customInput,
                    { backgroundColor: colors.input, borderColor: colors.borderStrong, color: colors.foreground },
                  ]}
                />
                <Pressable
                  onPress={() => applyWorkspace(customPath)}
                  disabled={!customPath.trim()}
                  style={[
                    styles.applyBtn,
                    { backgroundColor: customPath.trim() ? colors.primary : colors.tag },
                  ]}
                >
                  <Text
                    style={{
                      color: customPath.trim() ? colors.primaryForeground : colors.foregroundSubtlest,
                      fontSize: 13,
                      fontWeight: '600',
                    }}
                  >
                    {formatMsg(locale, 'mobile.picker.applyPath')}
                  </Text>
                </Pressable>
              </View>
            </ScrollView>
          )}
        </Pressable>
      </Pressable>
    </Modal>
  );
}

const styles = StyleSheet.create({
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.45)',
    justifyContent: 'flex-end',
  },
  tabletBackdrop: {
    justifyContent: 'center',
    alignItems: 'center',
    padding: 24,
  },
  sheet: {
    maxHeight: '82%',
    borderTopLeftRadius: 20,
    borderTopRightRadius: 20,
    borderTopWidth: StyleSheet.hairlineWidth,
  },
  tabletSheet: {
    width: '100%',
    maxWidth: 560,
    maxHeight: '84%',
    borderRadius: 20,
    borderWidth: StyleSheet.hairlineWidth,
  },
  header: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: SPACING.lg,
    paddingVertical: 14,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  headerLeft: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
  },
  backBtn: {
    padding: 2,
  },
  title: {
    fontSize: 16,
    fontWeight: '600',
  },
  content: {
    padding: SPACING.lg,
    gap: 10,
    paddingBottom: 32,
  },
  sectionLabel: {
    fontSize: 11,
    fontWeight: '600',
    letterSpacing: 0.6,
    textTransform: 'uppercase',
  },
  wsHeaderRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    marginTop: 8,
  },
  browseChip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 10,
    paddingVertical: 5,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
  },
  browseChipText: {
    fontSize: 12,
    fontWeight: '600',
  },
  list: {
    gap: 8,
  },
  row: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: 12,
    paddingVertical: 10,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
  },
  rowBody: {
    flex: 1,
    minWidth: 0,
  },
  rowTitle: {
    fontSize: 14,
    fontWeight: '500',
  },
  rowSub: {
    fontSize: 12,
    marginTop: 2,
  },
  monoSub: {
    fontSize: 11.5,
    fontFamily: MONO_FONT,
    marginTop: 2,
  },
  customRow: {
    flexDirection: 'row',
    gap: 8,
    marginTop: 6,
  },
  customInput: {
    flex: 1,
    height: 38,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 10,
    fontSize: 13,
    fontFamily: MONO_FONT,
  },
  applyBtn: {
    height: 38,
    paddingHorizontal: 14,
    borderRadius: RADIUS.sm,
    alignItems: 'center',
    justifyContent: 'center',
  },
  browserWrap: {
    maxHeight: 460,
  },
  pathBar: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    paddingHorizontal: SPACING.lg,
    paddingVertical: 10,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  pathBarText: {
    flex: 1,
    fontFamily: MONO_FONT,
    fontSize: 12,
  },
  useBtn: {
    paddingHorizontal: 10,
    paddingVertical: 6,
    borderRadius: RADIUS.sm,
  },
  useBtnText: {
    fontSize: 12,
    fontWeight: '600',
  },
  loadingWrap: {
    padding: 32,
    alignItems: 'center',
    gap: 8,
  },
  emptyText: {
    textAlign: 'center',
    paddingVertical: 20,
    fontSize: 13,
  },
});
