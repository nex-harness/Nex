import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  ActivityIndicator,
  Image,
  Keyboard,
  LayoutAnimation,
  Modal,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  UIManager,
  View,
  type NativeScrollEvent,
  type NativeSyntheticEvent,
} from 'react-native';
import { SafeAreaView, useSafeAreaInsets } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';
import { FlashList, type FlashListRef } from '@shopify/flash-list';
import {
  ArrowDown,
  Menu,
  PanelLeft,
  Plus,
  Settings,
  Wifi,
  WifiOff,
  X,
} from 'lucide-react-native';
import { emptyStreamState, formatMsg, type ChatTurnItem } from '@nex/shared';
import { useMobileStore, workspaceLeaf } from '@/store/useMobileStore';
import { TurnItemRow } from '@/components/TurnItemRow';
import { ApprovalBanner, ChatComposer } from '@/components/ChatComposer';
import { ModelPickerSheet } from '@/components/ModelPickerSheet';
import { RunnerWorkspaceSheet } from '@/components/RunnerWorkspaceSheet';
import { UIPromptCard } from '@/components/UIPromptCard';
import { SessionsPanel } from '@/components/SessionsPanel';
import { RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';
import { useResponsiveLayout } from '@/theme/useResponsiveLayout';

export default function ChatScreen() {
  const colors = useTheme();
  const router = useRouter();
  const layout = useResponsiveLayout();
  const insets = useSafeAreaInsets();
  const connected = useMobileStore((s) => s.connected);
  const locale = useMobileStore((s) => s.locale);
  const expandThinking = useMobileStore((s) => s.expandThinking);
  const runners = useMobileStore((s) => s.runners);
  const models = useMobileStore((s) => s.models);
  const sessions = useMobileStore((s) => s.sessions);
  const recentWorkspaces = useMobileStore((s) => s.recentWorkspaces);
  const activeSessionId = useMobileStore((s) => s.activeSessionId);
  const selectedRunnerId = useMobileStore((s) => s.selectedRunnerId);
  const selectedWorkspacePath = useMobileStore((s) => s.selectedWorkspacePath);
  const selectedProviderId = useMobileStore((s) => s.selectedProviderId);
  const selectedModelId = useMobileStore((s) => s.selectedModelId);
  const thinkingEffort = useMobileStore((s) => s.thinkingEffort);
  const permissionMode = useMobileStore((s) => s.permissionMode);
  const streams = useMobileStore((s) => s.streams);
  const loadingSessionId = useMobileStore((s) => s.loadingSessionId);
  const errorBanner = useMobileStore((s) => s.errorBanner);
  const clearErrorBanner = useMobileStore((s) => s.clearErrorBanner);
  const startNewChat = useMobileStore((s) => s.startNewChat);
  const selectRunner = useMobileStore((s) => s.selectRunner);
  const selectWorkspace = useMobileStore((s) => s.selectWorkspace);
  const browseRunnerDirs = useMobileStore((s) => s.browseRunnerDirs);
  const selectModel = useMobileStore((s) => s.selectModel);
  const setThinkingEffort = useMobileStore((s) => s.setThinkingEffort);
  const setPermissionMode = useMobileStore((s) => s.setPermissionMode);
  const sendMessage = useMobileStore((s) => s.sendMessage);
  const abortActiveSession = useMobileStore((s) => s.abortActiveSession);
  const resolveApproval = useMobileStore((s) => s.resolveApproval);
  const resolveUIPrompt = useMobileStore((s) => s.resolveUIPrompt);

  const [modelPickerOpen, setModelPickerOpen] = useState(false);
  const [runnerPickerOpen, setRunnerPickerOpen] = useState(false);
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [previewImage, setPreviewImage] = useState('');
  const [showJumpBottom, setShowJumpBottom] = useState(false);
  const [keyboardHeight, setKeyboardHeight] = useState(0);
  const listRef = useRef<FlashListRef<ChatTurnItem> | null>(null);

  useEffect(() => {
    if (Platform.OS === 'android' && UIManager.setLayoutAnimationEnabledExperimental) {
      UIManager.setLayoutAnimationEnabledExperimental(true);
    }
    const animate = (duration?: number) => {
      LayoutAnimation.configureNext({
        duration: duration && duration > 0 ? duration : 220,
        update: { type: LayoutAnimation.Types.keyboard },
      });
    };
    const showEvent = Platform.OS === 'ios' ? 'keyboardWillChangeFrame' : 'keyboardDidShow';
    const hideEvent = Platform.OS === 'ios' ? 'keyboardWillHide' : 'keyboardDidHide';

    const subShow = Keyboard.addListener(showEvent, (e) => {
      const endY = e.endCoordinates?.screenY ?? 0;
      const kbHeight = e.endCoordinates?.height ?? 0;
      // On iOS keyboardWillChangeFrame fires for show, resize (e.g. 3rd-party IME), and hide.
      // When the keyboard hides, screenY >= window height so (windowHeight - screenY) <= 0.
      const visibleHeight =
        Platform.OS === 'ios' && layout.height > 0 && endY > 0
          ? Math.max(0, Math.round(layout.height - endY))
          : Math.max(0, Math.round(kbHeight));
      animate(e.duration);
      setKeyboardHeight(visibleHeight);
    });
    const subDidShow =
      Platform.OS === 'ios'
        ? Keyboard.addListener('keyboardDidShow', (e) => {
            const endY = e.endCoordinates?.screenY ?? 0;
            const kbHeight = e.endCoordinates?.height ?? 0;
            const visibleHeight =
              layout.height > 0 && endY > 0
                ? Math.max(0, Math.round(layout.height - endY))
                : Math.max(0, Math.round(kbHeight));
            if (visibleHeight > 0) {
              setKeyboardHeight(visibleHeight);
            }
          })
        : null;
    const subHide = Keyboard.addListener(hideEvent, (e) => {
      animate(e.duration);
      setKeyboardHeight(0);
    });
    return () => {
      subShow.remove();
      subDidShow?.remove();
      subHide.remove();
    };
  }, [layout.height]);

  const activeSession = useMemo(
    () => sessions.find((s) => s.id === activeSessionId),
    [sessions, activeSessionId],
  );
  const stream = activeSessionId ? streams[activeSessionId] || emptyStreamState() : emptyStreamState();
  const selectedRunner = runners.find((r) => r.id === selectedRunnerId);
  const selectedModel = models.find((m) => m.provider_id === selectedProviderId && m.id === selectedModelId);
  const wsLeaf = workspaceLeaf(selectedWorkspacePath);

  const isLoading = Boolean(activeSessionId && loadingSessionId === activeSessionId && stream.items.length === 0);
  const showPermanentSidebar = layout.useSplitView && !sidebarCollapsed;
  const bottomInset = keyboardHeight > 0 ? keyboardHeight : insets.bottom;

  const handleScroll = (e: NativeSyntheticEvent<NativeScrollEvent>) => {
    const { contentOffset, contentSize, layoutMeasurement } = e.nativeEvent;
    const distanceFromBottom = contentSize.height - (contentOffset.y + layoutMeasurement.height);
    setShowJumpBottom(distanceFromBottom > 180);
  };

  const scrollToBottom = () => {
    listRef.current?.scrollToEnd({ animated: true });
    setShowJumpBottom(false);
  };

  return (
    <SafeAreaView
      style={[styles.safe, { backgroundColor: colors.background }]}
      edges={['top', 'left', 'right']}
    >
      <View style={styles.splitContainer}>
        {showPermanentSidebar && (
          <View
            testID="ipad-split-sidebar"
            style={[
              styles.sidebarPane,
              {
                width: layout.sidebarWidth,
                borderRightColor: colors.border,
                backgroundColor: colors.sidebar,
              },
            ]}
          >
            <SessionsPanel mode="sidebar" />
          </View>
        )}

        <View style={styles.mainPane}>
          {/* Top Bar */}
          <View style={[styles.header, { backgroundColor: colors.header, borderBottomColor: colors.border }]}>
            {layout.useSplitView ? (
              <Pressable
                onPress={() => setSidebarCollapsed((v) => !v)}
                hitSlop={10}
                style={styles.headerBtn}
                accessibilityLabel="Toggle sidebar"
              >
                <PanelLeft size={19} color={colors.foreground} />
              </Pressable>
            ) : (
              <Pressable onPress={() => router.push('/sessions')} hitSlop={10} style={styles.headerBtn}>
                <Menu size={20} color={colors.foreground} />
              </Pressable>
            )}

            <Pressable onPress={() => setRunnerPickerOpen(true)} style={styles.headerCenter}>
              <Text numberOfLines={1} style={[styles.headerTitle, { color: colors.foreground }]}>
                {activeSession?.title || formatMsg(locale, 'mobile.chat.newTask')}
              </Text>
              <View style={styles.headerSubRow}>
                {connected ? (
                  <Wifi size={11} color={colors.success} />
                ) : (
                  <WifiOff size={11} color={colors.warning} />
                )}
                <Text numberOfLines={1} style={[styles.headerSub, { color: colors.foregroundSubtlest }]}>
                  {selectedRunner?.name || selectedRunnerId || formatMsg(locale, 'mobile.chat.noRunner')}
                  {wsLeaf ? ` · ${wsLeaf}` : ''}
                </Text>
              </View>
            </Pressable>

            <View style={styles.headerRight}>
              {!showPermanentSidebar && (
                <Pressable onPress={() => startNewChat()} hitSlop={8} style={styles.headerBtn}>
                  <Plus size={20} color={colors.foreground} />
                </Pressable>
              )}
              <Pressable onPress={() => router.push('/settings')} hitSlop={8} style={styles.headerBtn}>
                <Settings size={18} color={colors.foregroundSubtle} />
              </Pressable>
            </View>
          </View>

          {Boolean(errorBanner) && (
            <Pressable
              onPress={clearErrorBanner}
              style={[styles.errorBar, { backgroundColor: colors.destructiveSurface }]}
            >
              <Text numberOfLines={2} style={[styles.errorBarText, { color: colors.destructive }]}>
                {errorBanner}
              </Text>
              <X size={14} color={colors.destructive} />
            </Pressable>
          )}

          <View style={[styles.flex, { paddingBottom: bottomInset }]}>
            <View style={styles.flex}>
              {isLoading ? (
                <Pressable style={styles.center} onPress={Keyboard.dismiss}>
                  <ActivityIndicator size="small" color={colors.foregroundSubtle} />
                </Pressable>
              ) : stream.items.length === 0 ? (
                <Pressable style={styles.emptyWrap} onPress={Keyboard.dismiss}>
                  <Text style={[styles.emptyTitle, { color: colors.foreground }]}>
                    {formatMsg(locale, 'mobile.chat.emptyTitle')}
                  </Text>
                  <Text style={[styles.emptySub, { color: colors.foregroundSubtle }]}>
                    {formatMsg(locale, 'mobile.chat.emptySubtitle')}
                  </Text>
                </Pressable>
              ) : (
                <FlashList<ChatTurnItem>
                  ref={listRef}
                  data={stream.items}
                  keyExtractor={(it) => it.id}
                  contentContainerStyle={styles.listContent}
                  onScroll={handleScroll}
                  scrollEventThrottle={100}
                  keyboardDismissMode={Platform.OS === 'ios' ? 'interactive' : 'on-drag'}
                  keyboardShouldPersistTaps="handled"
                  renderItem={({ item }) => (
                    <Pressable
                      onPress={keyboardHeight > 0 ? Keyboard.dismiss : undefined}
                      style={[
                        styles.centeredColumn,
                        layout.isTablet && { maxWidth: layout.contentMaxWidth },
                      ]}
                    >
                      <TurnItemRow
                        item={item}
                        locale={locale}
                        expandThinking={expandThinking}
                        onOpenImage={setPreviewImage}
                      />
                    </Pressable>
                  )}
                />
              )}

              {showJumpBottom && (
                <Pressable
                  onPress={scrollToBottom}
                  style={[
                    styles.jumpBtn,
                    { backgroundColor: colors.surfaceElevated, borderColor: colors.borderStrong },
                  ]}
                  accessibilityLabel={formatMsg(locale, 'mobile.chat.scrollToBottom')}
                >
                  <ArrowDown size={15} color={colors.foreground} />
                  <Text style={[styles.jumpBtnText, { color: colors.foreground }]}>
                    {formatMsg(locale, 'mobile.chat.scrollToBottom')}
                  </Text>
                </Pressable>
              )}
            </View>

            <View
              style={[
                styles.bottomDock,
                layout.isTablet && { alignSelf: 'center', width: '100%', maxWidth: layout.contentMaxWidth },
              ]}
            >
              {stream.pendingApproval && (
                <ApprovalBanner
                  locale={locale}
                  toolName={stream.pendingApproval.toolName}
                  command={(() => {
                    try {
                      const a = JSON.parse(stream.pendingApproval.argsJson || '{}') as Record<string, unknown>;
                      return typeof a.command === 'string' ? a.command : stream.pendingApproval.argsJson;
                    } catch {
                      return stream.pendingApproval.argsJson;
                    }
                  })()}
                  onApprove={() => resolveApproval(stream.pendingApproval!.approvalId, true)}
                  onDeny={() => resolveApproval(stream.pendingApproval!.approvalId, false)}
                />
              )}

              {stream.pendingUIPrompt && (
                <UIPromptCard
                  prompt={stream.pendingUIPrompt}
                  locale={locale}
                  onResolve={resolveUIPrompt}
                />
              )}

              <ChatComposer
                locale={locale}
                running={stream.running}
                keyboardVisible={keyboardHeight > 0}
                modelLabel={selectedModel?.display_name || selectedModelId}
                runnerLabel={selectedRunner?.name || selectedRunnerId}
                workspaceLabel={wsLeaf}
                runnerOnline={selectedRunner?.status === 'online'}
                onOpenModelPicker={() => {
                  Keyboard.dismiss();
                  setModelPickerOpen(true);
                }}
                onOpenRunnerWorkspacePicker={() => {
                  Keyboard.dismiss();
                  setRunnerPickerOpen(true);
                }}
                onSend={sendMessage}
                onAbort={abortActiveSession}
              />
            </View>
          </View>
        </View>
      </View>

      {/* Decoupled Model + Effort + Permission sheet */}
      <ModelPickerSheet
        visible={modelPickerOpen}
        onClose={() => setModelPickerOpen(false)}
        locale={locale}
        models={models}
        selectedProviderId={selectedProviderId}
        selectedModelId={selectedModelId}
        thinkingEffort={thinkingEffort}
        permissionMode={permissionMode}
        onSelectModel={(pid, mid) => selectModel(pid, mid)}
        onSelectEffort={setThinkingEffort}
        onSelectPermissionMode={setPermissionMode}
      />

      {/* Decoupled Runner + Workspace sheet */}
      <RunnerWorkspaceSheet
        visible={runnerPickerOpen}
        onClose={() => setRunnerPickerOpen(false)}
        locale={locale}
        runners={runners}
        sessions={sessions}
        recentWorkspaces={recentWorkspaces}
        selectedRunnerId={selectedRunnerId}
        selectedWorkspacePath={selectedWorkspacePath}
        onSelectRunner={(rid) => selectRunner(rid)}
        onSelectWorkspace={(path, rid) => selectWorkspace(path, rid)}
        onBrowseDirs={browseRunnerDirs}
      />

      <Modal visible={Boolean(previewImage)} transparent animationType="fade" onRequestClose={() => setPreviewImage('')}>
        <Pressable style={styles.imgBackdrop} onPress={() => setPreviewImage('')}>
          <Image source={{ uri: previewImage }} style={styles.imgFull} resizeMode="contain" />
        </Pressable>
      </Modal>
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safe: { flex: 1 },
  flex: { flex: 1 },
  splitContainer: {
    flex: 1,
    flexDirection: 'row',
  },
  sidebarPane: {
    borderRightWidth: StyleSheet.hairlineWidth,
  },
  mainPane: {
    flex: 1,
    minWidth: 0,
  },
  centeredColumn: {
    width: '100%',
    alignSelf: 'center',
  },
  bottomDock: {
    width: '100%',
  },
  header: {
    height: 52,
    borderBottomWidth: StyleSheet.hairlineWidth,
    flexDirection: 'row',
    alignItems: 'center',
    paddingHorizontal: SPACING.sm,
    gap: 4,
  },
  headerBtn: {
    width: 36,
    height: 36,
    borderRadius: 18,
    alignItems: 'center',
    justifyContent: 'center',
  },
  headerCenter: {
    flex: 1,
    alignItems: 'center',
    minWidth: 0,
  },
  headerTitle: {
    fontSize: 15.5,
    fontWeight: '600',
  },
  headerSubRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    marginTop: 1,
  },
  headerSub: {
    fontSize: 11.5,
  },
  headerRight: {
    flexDirection: 'row',
    alignItems: 'center',
  },
  errorBar: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: SPACING.md,
    paddingVertical: 8,
    gap: 8,
  },
  errorBarText: {
    flex: 1,
    fontSize: 12.5,
  },
  center: {
    flex: 1,
    alignItems: 'center',
    justifyContent: 'center',
  },
  emptyWrap: {
    flex: 1,
    alignItems: 'center',
    justifyContent: 'center',
    paddingHorizontal: 32,
    gap: 8,
  },
  emptyTitle: {
    fontSize: 20,
    fontWeight: '600',
    letterSpacing: -0.3,
  },
  emptySub: {
    fontSize: 14,
    textAlign: 'center',
    lineHeight: 20,
    maxWidth: 420,
  },
  listContent: {
    paddingHorizontal: SPACING.lg,
    paddingTop: SPACING.lg,
    paddingBottom: SPACING.lg,
  },
  jumpBtn: {
    position: 'absolute',
    right: SPACING.lg,
    bottom: SPACING.md,
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 12,
    paddingVertical: 7,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
  },
  jumpBtnText: {
    fontSize: 12,
    fontWeight: '600',
  },
  imgBackdrop: {
    flex: 1,
    backgroundColor: 'rgba(0,0,0,0.92)',
    alignItems: 'center',
    justifyContent: 'center',
    padding: 16,
  },
  imgFull: {
    width: '100%',
    height: '85%',
    borderRadius: RADIUS.sm,
  },
});
