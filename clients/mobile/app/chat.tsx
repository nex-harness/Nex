import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ActivityIndicator,
  Animated,
  Image,
  Keyboard,
  LayoutAnimation,
  Modal,
  PanResponder,
  Platform,
  Pressable,
  RefreshControl,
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
  Equal,
  PanelLeft,
  Plus,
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
import { NavigationDrawerContent } from '@/components/NavigationDrawerContent';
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
  const skills = useMobileStore((s) => s.skills);
  const plugins = useMobileStore((s) => s.plugins);
  const workflows = useMobileStore((s) => s.workflows);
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
  const selectSession = useMobileStore((s) => s.selectSession);
  const loadOlderEvents = useMobileStore((s) => s.loadOlderEvents);
  const startNewChat = useMobileStore((s) => s.startNewChat);
  const selectRunner = useMobileStore((s) => s.selectRunner);
  const selectWorkspace = useMobileStore((s) => s.selectWorkspace);
  const browseRunnerDirs = useMobileStore((s) => s.browseRunnerDirs);
  const searchWorkspaceFiles = useMobileStore((s) => s.searchWorkspaceFiles);
  const listWorkspaceWorkflows = useMobileStore((s) => s.listWorkspaceWorkflows);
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
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [previewImage, setPreviewImage] = useState('');
  const [showJumpBottom, setShowJumpBottom] = useState(false);
  const [keyboardHeight, setKeyboardHeight] = useState(0);
  const listRef = useRef<FlashListRef<ChatTurnItem> | null>(null);

  const drawerWidth = useMemo(
    () => Math.min(330, Math.round(layout.width * 0.82)),
    [layout.width],
  );
  const drawerProgress = useRef(new Animated.Value(0)).current;
  const drawerOpenRef = useRef(false);
  drawerOpenRef.current = drawerOpen;

  const animateDrawer = useCallback(
    (open: boolean) => {
      if (open) {
        Keyboard.dismiss();
      }
      setDrawerOpen(open);
      Animated.spring(drawerProgress, {
        toValue: open ? 1 : 0,
        useNativeDriver: true,
        damping: 26,
        stiffness: 260,
        mass: 0.9,
      }).start();
    },
    [drawerProgress],
  );

  // Close drawer automatically if rotating into tablet split-view
  useEffect(() => {
    if (layout.useSplitView && drawerOpen) {
      setDrawerOpen(false);
      drawerProgress.setValue(0);
    }
  }, [layout.useSplitView, drawerOpen, drawerProgress]);

  const edgePanResponder = useMemo(
    () =>
      PanResponder.create({
        onMoveShouldSetPanResponder: (_evt, gs) => {
          if (layout.useSplitView) return false;
          const isHorizontal = Math.abs(gs.dx) > 10 && Math.abs(gs.dx) > Math.abs(gs.dy) * 1.4;
          if (!isHorizontal) return false;
          if (drawerOpenRef.current) {
            return gs.dx < -10;
          }
          // Open from left edge (first 36pt of screen)
          return gs.x0 <= 36 && gs.dx > 10;
        },
        onPanResponderGrant: () => {
          Keyboard.dismiss();
        },
        onPanResponderMove: (_evt, gs) => {
          const base = drawerOpenRef.current ? drawerWidth : 0;
          const next = Math.max(0, Math.min(drawerWidth, base + gs.dx));
          drawerProgress.setValue(next / Math.max(1, drawerWidth));
        },
        onPanResponderRelease: (_evt, gs) => {
          const base = drawerOpenRef.current ? drawerWidth : 0;
          const projected = base + gs.dx + gs.vx * 120;
          const shouldOpen = projected > drawerWidth * 0.42;
          animateDrawer(shouldOpen);
        },
        onPanResponderTerminate: () => {
          animateDrawer(drawerOpenRef.current);
        },
      }),
    [layout.useSplitView, drawerWidth, drawerProgress, animateDrawer],
  );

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
  const scrolledSessionRef = useRef<string>('');
  const nearBottomRef = useRef(true);
  const loadingOlderRef = useRef(false);
  const prevItemCountRef = useRef(0);
  const prevFirstItemIdRef = useRef('');

  const scrollToBottom = useCallback((animated = true) => {
    if (stream.items.length === 0) return;
    requestAnimationFrame(() => {
      listRef.current?.scrollToEnd({ animated });
    });
    setShowJumpBottom(false);
    nearBottomRef.current = true;
  }, [stream.items.length]);

  const handleLoadOlder = useCallback(async () => {
    if (!activeSessionId || !stream.hasMoreHistory || stream.loadingOlderHistory) return;
    loadingOlderRef.current = true;
    nearBottomRef.current = false;
    try {
      await loadOlderEvents(activeSessionId);
    } finally {
      setTimeout(() => {
        loadingOlderRef.current = false;
      }, 250);
    }
  }, [activeSessionId, stream.hasMoreHistory, stream.loadingOlderHistory, loadOlderEvents]);

  // Auto-scroll to the latest message whenever a session finishes loading or receives new items while near bottom
  useEffect(() => {
    if (!activeSessionId || stream.items.length === 0) {
      prevItemCountRef.current = 0;
      prevFirstItemIdRef.current = '';
      return;
    }
    const firstId = stream.items[0]?.id || '';
    const prependedOlder =
      scrolledSessionRef.current === activeSessionId &&
      prevFirstItemIdRef.current !== '' &&
      firstId !== prevFirstItemIdRef.current &&
      stream.items.length > prevItemCountRef.current;

    prevItemCountRef.current = stream.items.length;
    prevFirstItemIdRef.current = firstId;

    if (prependedOlder || loadingOlderRef.current) {
      return;
    }

    if (scrolledSessionRef.current !== activeSessionId) {
      scrolledSessionRef.current = activeSessionId;
      nearBottomRef.current = true;
      const t = setTimeout(() => {
        listRef.current?.scrollToEnd({ animated: false });
      }, 60);
      return () => clearTimeout(t);
    }
    if (nearBottomRef.current) {
      const t = setTimeout(() => {
        listRef.current?.scrollToEnd({ animated: true });
      }, 40);
      return () => clearTimeout(t);
    }
  }, [activeSessionId, stream.items]);

  const handleSendAndScroll = useCallback(
    async (text: string, attachments: Parameters<typeof sendMessage>[1]) => {
      nearBottomRef.current = true;
      await sendMessage(text, attachments);
      setTimeout(() => {
        listRef.current?.scrollToEnd({ animated: true });
      }, 60);
    },
    [sendMessage],
  );

  const handleScroll = (e: NativeSyntheticEvent<NativeScrollEvent>) => {
    const { contentOffset, contentSize, layoutMeasurement } = e.nativeEvent;
    const distanceFromBottom = contentSize.height - (contentOffset.y + layoutMeasurement.height);
    nearBottomRef.current = distanceFromBottom < 180;
    setShowJumpBottom(distanceFromBottom > 180);
  };

  const navigateFromDrawer = useCallback(
    (path: '/sessions' | '/runners' | '/servers' | '/settings') => {
      if (drawerOpenRef.current) {
        animateDrawer(false);
      }
      router.push(path);
    },
    [animateDrawer, router],
  );

  const handleDrawerSelectSession = useCallback(
    (sessionId: string) => {
      void selectSession(sessionId);
      if (drawerOpenRef.current) {
        animateDrawer(false);
      }
    },
    [selectSession, animateDrawer],
  );

  const handleDrawerNewChat = useCallback(() => {
    startNewChat();
    if (drawerOpenRef.current) {
      animateDrawer(false);
    }
  }, [startNewChat, animateDrawer]);

  const drawerContent = (
    <NavigationDrawerContent
      onSelectSession={handleDrawerSelectSession}
      onOpenAllChats={() => navigateFromDrawer('/sessions')}
      onOpenRunners={() => navigateFromDrawer('/runners')}
      onOpenServers={() => navigateFromDrawer('/servers')}
      onOpenSettings={() => navigateFromDrawer('/settings')}
      onNewChat={handleDrawerNewChat}
    />
  );

  const mainTranslateX = drawerProgress.interpolate({
    inputRange: [0, 1],
    outputRange: [0, drawerWidth],
  });
  const drawerTranslateX = drawerProgress.interpolate({
    inputRange: [0, 1],
    outputRange: [-drawerWidth * 0.28, 0],
  });
  const dimOpacity = drawerProgress.interpolate({
    inputRange: [0, 1],
    outputRange: [0, 0.36],
  });

  return (
    <View
      style={[styles.rootContainer, { backgroundColor: colors.background }]}
      {...(!layout.useSplitView ? edgePanResponder.panHandlers : {})}
    >
      {/* Underlying slide-out drawer on compact / portrait screens (Claude iOS style) */}
      {!layout.useSplitView && (
        <Animated.View
          testID="mobile-nav-drawer"
          pointerEvents={drawerOpen ? 'auto' : 'none'}
          style={[
            styles.drawerUnderlay,
            {
              width: drawerWidth,
              backgroundColor: colors.background,
              transform: [{ translateX: drawerTranslateX }],
            },
          ]}
        >
          {drawerContent}
        </Animated.View>
      )}

      {/* Main chat stage (slides right when drawer opens on phone; sits next to permanent sidebar on iPad) */}
      <Animated.View
        style={[
          styles.mainStage,
          { backgroundColor: colors.background },
          !layout.useSplitView && {
            transform: [{ translateX: mainTranslateX }],
            borderLeftWidth: drawerOpen ? StyleSheet.hairlineWidth : 0,
            borderLeftColor: colors.borderStrong,
            borderTopLeftRadius: drawerOpen ? 24 : 0,
            borderBottomLeftRadius: drawerOpen ? 24 : 0,
            overflow: 'hidden',
          },
        ]}
      >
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
                    backgroundColor: colors.background,
                  },
                ]}
              >
                {drawerContent}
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
                  <Pressable
                    onPress={() => animateDrawer(!drawerOpen)}
                    hitSlop={10}
                    style={[
                      styles.drawerTriggerBtn,
                      { backgroundColor: colors.surface, borderColor: colors.border },
                    ]}
                    accessibilityLabel="Open navigation drawer"
                  >
                    <Equal size={18} color={colors.foreground} />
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
                    <Pressable
                      onPress={() => startNewChat()}
                      hitSlop={8}
                      style={styles.headerBtn}
                      accessibilityLabel={formatMsg(locale, 'mobile.drawer.newChat')}
                    >
                      <Plus size={20} color={colors.foreground} />
                    </Pressable>
                  )}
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
                  onContentSizeChange={() => {
                    if (nearBottomRef.current && !loadingOlderRef.current && stream.items.length > 0) {
                      listRef.current?.scrollToEnd({ animated: false });
                    }
                  }}
                  scrollEventThrottle={100}
                  keyboardDismissMode={Platform.OS === 'ios' ? 'interactive' : 'on-drag'}
                  keyboardShouldPersistTaps="handled"
                  refreshControl={
                    stream.hasMoreHistory ? (
                      <RefreshControl
                        refreshing={Boolean(stream.loadingOlderHistory)}
                        onRefresh={() => void handleLoadOlder()}
                        tintColor={colors.foregroundSubtle}
                      />
                    ) : undefined
                  }
                  ListHeaderComponent={
                    stream.hasMoreHistory ? (
                      <Pressable
                        onPress={() => void handleLoadOlder()}
                        disabled={Boolean(stream.loadingOlderHistory)}
                        style={[
                          styles.loadOlderPill,
                          { backgroundColor: colors.surface, borderColor: colors.border },
                        ]}
                      >
                        {stream.loadingOlderHistory && (
                          <ActivityIndicator size="small" color={colors.foregroundSubtle} style={{ transform: [{ scale: 0.75 }] }} />
                        )}
                        <Text style={[styles.loadOlderText, { color: colors.foregroundSubtle }]}>
                          {formatMsg(
                            locale,
                            stream.loadingOlderHistory ? 'mobile.chat.loadingOlder' : 'mobile.chat.loadOlder',
                          )}
                        </Text>
                      </Pressable>
                    ) : null
                  }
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
                  onPress={() => scrollToBottom(true)}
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
                  approvalDirectory={stream.pendingApproval.approvalDirectory}
                  approvalScopeKind={stream.pendingApproval.approvalScopeKind}
                  approvalScopeLabel={stream.pendingApproval.approvalScopeLabel}
                  approvalWarning={stream.pendingApproval.approvalWarning}
                  canSwitchToFullAccess={stream.pendingApproval.canSwitchToFullAccess}
                  onApproveDirectory={() =>
                    resolveApproval(stream.pendingApproval!.approvalId, true, { approveDirectory: true })
                  }
                  onApproveScope={() =>
                    resolveApproval(stream.pendingApproval!.approvalId, true, { approveScope: true })
                  }
                  onApproveFullAccess={() =>
                    resolveApproval(stream.pendingApproval!.approvalId, true, { switchToFullAccess: true })
                  }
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
                selectedModel={selectedModel}
                thinkingEffort={thinkingEffort}
                permissionMode={permissionMode}
                runnerLabel={selectedRunner?.name || selectedRunnerId}
                workspaceLabel={wsLeaf}
                runnerOnline={selectedRunner?.status === 'online'}
                sessions={sessions}
                activeSessionId={activeSessionId}
                skills={skills}
                plugins={plugins}
                workflows={workflows}
                onSearchWorkspaceFiles={searchWorkspaceFiles}
                onListWorkspaceWorkflows={listWorkspaceWorkflows}
                onOpenModelPicker={() => {
                  Keyboard.dismiss();
                  setModelPickerOpen(true);
                }}
                onOpenRunnerWorkspacePicker={() => {
                  Keyboard.dismiss();
                  setRunnerPickerOpen(true);
                }}
                onSend={handleSendAndScroll}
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

        {/* Tap anywhere on dimmed chat pane to dismiss slide-out drawer */}
        {!layout.useSplitView && (
          <Animated.View
            pointerEvents={drawerOpen ? 'auto' : 'none'}
            style={[styles.drawerDimOverlay, { opacity: dimOpacity }]}
          >
            <Pressable style={StyleSheet.absoluteFill} onPress={() => animateDrawer(false)} />
          </Animated.View>
        )}
      </Animated.View>
    </View>
  );
}

const styles = StyleSheet.create({
  rootContainer: { flex: 1 },
  drawerUnderlay: {
    position: 'absolute',
    top: 0,
    bottom: 0,
    left: 0,
    zIndex: 1,
  },
  mainStage: {
    flex: 1,
    zIndex: 2,
  },
  drawerDimOverlay: {
    position: 'absolute',
    top: 0,
    right: 0,
    bottom: 0,
    left: 0,
    backgroundColor: '#000000',
    zIndex: 20,
  },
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
  drawerTriggerBtn: {
    width: 36,
    height: 36,
    borderRadius: 18,
    borderWidth: StyleSheet.hairlineWidth,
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
  loadOlderPill: {
    alignSelf: 'center',
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 14,
    paddingVertical: 7,
    marginBottom: SPACING.md,
  },
  loadOlderText: {
    fontSize: 12.5,
    fontWeight: '500',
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
