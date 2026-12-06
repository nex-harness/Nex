import React, { useMemo, useState } from 'react';
import {
  ActivityIndicator,
  Image,
  KeyboardAvoidingView,
  Modal,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';
import { FlashList } from '@shopify/flash-list';
import {
  Menu,
  Plus,
  Settings,
  Wifi,
  WifiOff,
  X,
} from 'lucide-react-native';
import { emptyStreamState, type ChatTurnItem } from '@nex/shared';
import { useMobileStore } from '@/store/useMobileStore';
import { TurnItemRow } from '@/components/TurnItemRow';
import { ApprovalBanner, ChatComposer } from '@/components/ChatComposer';
import { ModelRunnerSheet } from '@/components/ModelRunnerSheet';
import { RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

export default function ChatScreen() {
  const colors = useTheme();
  const router = useRouter();
  const connected = useMobileStore((s) => s.connected);
  const locale = useMobileStore((s) => s.locale);
  const expandThinking = useMobileStore((s) => s.expandThinking);
  const runners = useMobileStore((s) => s.runners);
  const models = useMobileStore((s) => s.models);
  const sessions = useMobileStore((s) => s.sessions);
  const activeSessionId = useMobileStore((s) => s.activeSessionId);
  const selectedRunnerId = useMobileStore((s) => s.selectedRunnerId);
  const selectedProviderId = useMobileStore((s) => s.selectedProviderId);
  const selectedModelId = useMobileStore((s) => s.selectedModelId);
  const thinkingEffort = useMobileStore((s) => s.thinkingEffort);
  const streams = useMobileStore((s) => s.streams);
  const loadingSessionId = useMobileStore((s) => s.loadingSessionId);
  const errorBanner = useMobileStore((s) => s.errorBanner);
  const clearErrorBanner = useMobileStore((s) => s.clearErrorBanner);
  const startNewChat = useMobileStore((s) => s.startNewChat);
  const selectRunner = useMobileStore((s) => s.selectRunner);
  const selectModel = useMobileStore((s) => s.selectModel);
  const setThinkingEffort = useMobileStore((s) => s.setThinkingEffort);
  const sendMessage = useMobileStore((s) => s.sendMessage);
  const abortActiveSession = useMobileStore((s) => s.abortActiveSession);
  const resolveApproval = useMobileStore((s) => s.resolveApproval);

  const [pickerOpen, setPickerOpen] = useState(false);
  const [previewImage, setPreviewImage] = useState('');

  const activeSession = useMemo(
    () => sessions.find((s) => s.id === activeSessionId),
    [sessions, activeSessionId],
  );
  const stream = activeSessionId ? streams[activeSessionId] || emptyStreamState() : emptyStreamState();
  const selectedRunner = runners.find((r) => r.id === selectedRunnerId);
  const selectedModel = models.find((m) => m.provider_id === selectedProviderId && m.id === selectedModelId);

  const isLoading = Boolean(activeSessionId && loadingSessionId === activeSessionId && stream.items.length === 0);

  return (
    <SafeAreaView style={[styles.safe, { backgroundColor: colors.background }]} edges={['top', 'bottom']}>
      {/* Top Bar */}
      <View style={[styles.header, { backgroundColor: colors.header, borderBottomColor: colors.border }]}>
        <Pressable onPress={() => router.push('/sessions')} hitSlop={10} style={styles.headerBtn}>
          <Menu size={20} color={colors.foreground} />
        </Pressable>

        <Pressable onPress={() => setPickerOpen(true)} style={styles.headerCenter}>
          <Text numberOfLines={1} style={[styles.headerTitle, { color: colors.foreground }]}>
            {activeSession?.title || 'New Task'}
          </Text>
          <View style={styles.headerSubRow}>
            {connected ? (
              <Wifi size={11} color={colors.success} />
            ) : (
              <WifiOff size={11} color={colors.warning} />
            )}
            <Text numberOfLines={1} style={[styles.headerSub, { color: colors.foregroundSubtlest }]}>
              {selectedRunner?.name || selectedRunnerId || 'No runner'} · {selectedModel?.display_name || selectedModelId || 'Model'}
            </Text>
          </View>
        </Pressable>

        <View style={styles.headerRight}>
          <Pressable onPress={() => startNewChat()} hitSlop={8} style={styles.headerBtn}>
            <Plus size={20} color={colors.foreground} />
          </Pressable>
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

      <KeyboardAvoidingView
        style={styles.flex}
        behavior={Platform.OS === 'ios' ? 'padding' : undefined}
        keyboardVerticalOffset={0}
      >
        <View style={styles.flex}>
          {isLoading ? (
            <View style={styles.center}>
              <ActivityIndicator size="small" color={colors.foregroundSubtle} />
            </View>
          ) : stream.items.length === 0 ? (
            <View style={styles.emptyWrap}>
              <Text style={[styles.emptyTitle, { color: colors.foreground }]}>Ready when you are.</Text>
              <Text style={[styles.emptySub, { color: colors.foregroundSubtle }]}>
                Pick a runner and ask Nex to inspect code, run checks, or kick off a task.
              </Text>
            </View>
          ) : (
            <FlashList<ChatTurnItem>
              data={stream.items}
              keyExtractor={(it) => it.id}
              contentContainerStyle={styles.listContent}
              renderItem={({ item }) => (
                <TurnItemRow
                  item={item}
                  locale={locale}
                  expandThinking={expandThinking}
                  onOpenImage={setPreviewImage}
                />
              )}
            />
          )}
        </View>

        {stream.pendingApproval && (
          <ApprovalBanner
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

        <ChatComposer
          locale={locale}
          running={stream.running}
          modelLabel={selectedModel?.display_name || selectedModelId}
          runnerLabel={selectedRunner?.name || selectedRunnerId}
          onOpenPicker={() => setPickerOpen(true)}
          onSend={sendMessage}
          onAbort={abortActiveSession}
        />
      </KeyboardAvoidingView>

      <ModelRunnerSheet
        visible={pickerOpen}
        onClose={() => setPickerOpen(false)}
        runners={runners}
        models={models}
        selectedRunnerId={selectedRunnerId}
        selectedProviderId={selectedProviderId}
        selectedModelId={selectedModelId}
        thinkingEffort={thinkingEffort}
        onSelectRunner={(rid) => selectRunner(rid)}
        onSelectModel={(pid, mid) => selectModel(pid, mid)}
        onSelectEffort={setThinkingEffort}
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
  },
  listContent: {
    paddingHorizontal: SPACING.lg,
    paddingTop: SPACING.lg,
    paddingBottom: SPACING.lg,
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
