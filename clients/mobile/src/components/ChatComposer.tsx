import React, { useState } from 'react';
import {
  Image,
  Keyboard,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import * as Haptics from 'expo-haptics';
import * as ImagePicker from 'expo-image-picker';
import {
  ArrowUp,
  ChevronDown,
  Cpu,
  Folder,
  ImagePlus,
  Monitor,
  ShieldAlert,
  Square,
  X,
} from 'lucide-react-native';
import { formatMsg, type LocaleCode } from '@nex/shared';
import type { MobileComposerAttachment } from '@/store/useMobileStore';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

export function ChatComposer({
  locale,
  running,
  keyboardVisible = false,
  modelLabel,
  runnerLabel,
  workspaceLabel,
  runnerOnline,
  onOpenModelPicker,
  onOpenRunnerWorkspacePicker,
  onSend,
  onAbort,
}: {
  locale: LocaleCode;
  running: boolean;
  keyboardVisible?: boolean;
  modelLabel: string;
  runnerLabel: string;
  workspaceLabel: string;
  runnerOnline: boolean;
  onOpenModelPicker: () => void;
  onOpenRunnerWorkspacePicker: () => void;
  onSend: (text: string, attachments: MobileComposerAttachment[]) => Promise<void>;
  onAbort: () => void;
}) {
  const colors = useTheme();
  const [text, setText] = useState('');
  const [attachments, setAttachments] = useState<MobileComposerAttachment[]>([]);

  const canSend = text.trim().length > 0 || attachments.length > 0;

  const pickImage = async () => {
    const res = await ImagePicker.launchImageLibraryAsync({
      mediaTypes: ['images'],
      quality: 0.8,
      base64: true,
    });
    if (res.canceled || !res.assets?.length) return;
    const asset = res.assets[0];
    if (!asset.base64) return;
    setAttachments((prev) => [
      ...prev,
      {
        id: `${Date.now()}_${Math.random().toString(36).slice(2, 6)}`,
        uri: asset.uri,
        mimeType: asset.mimeType || 'image/jpeg',
        dataB64: asset.base64!,
      },
    ]);
  };

  const handleSend = async () => {
    if (!canSend) return;
    void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Light).catch(() => {});
    const payloadText = text;
    const payloadAtts = attachments;
    setText('');
    setAttachments([]);
    Keyboard.dismiss();
    await onSend(payloadText, payloadAtts);
  };

  return (
    <View style={[styles.outer, { borderTopColor: colors.border, backgroundColor: colors.background }]}>
      {attachments.length > 0 && (
        <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={styles.attRow}>
          {attachments.map((att) => (
            <View key={att.id} style={[styles.attItem, { borderColor: colors.border }]}>
              <Image source={{ uri: att.uri }} style={styles.attThumb} />
              <Pressable
                onPress={() => setAttachments((prev) => prev.filter((a) => a.id !== att.id))}
                style={[styles.attRemove, { backgroundColor: colors.primary }]}
              >
                <X size={11} color={colors.primaryForeground} />
              </Pressable>
            </View>
          ))}
        </ScrollView>
      )}

      {/* Dedicated Runner + Workspace bar (decoupled from Model picker) */}
      <View style={styles.contextStrip}>
        <Pressable
          onPress={onOpenRunnerWorkspacePicker}
          testID="composer-runner-ws-pill"
          style={[styles.contextPill, { backgroundColor: colors.surface, borderColor: colors.border }]}
        >
          <Monitor size={12} color={runnerOnline ? colors.success : colors.foregroundSubtlest} />
          <Text numberOfLines={1} style={[styles.contextPillText, { color: colors.foreground }]}>
            {runnerLabel || formatMsg(locale, 'mobile.chat.selectRunner')}
          </Text>
          <Text style={{ color: colors.foregroundSubtlest, fontSize: 11 }}>/</Text>
          <Folder size={12} color={colors.foregroundSubtle} />
          <Text numberOfLines={1} style={[styles.contextPillWs, { color: colors.foregroundSubtle }]}>
            {workspaceLabel || formatMsg(locale, 'mobile.chat.selectWorkspace')}
          </Text>
        </Pressable>
      </View>

      <View style={[styles.box, { backgroundColor: colors.input, borderColor: colors.borderStrong }]}>
        <TextInput
          value={text}
          onChangeText={setText}
          placeholder={formatMsg(locale, 'chat.askNexAnythingFileSession')}
          placeholderTextColor={colors.foregroundSubtlest}
          multiline
          maxLength={20000}
          style={[styles.input, { color: colors.foreground }]}
          returnKeyType="send"
          enablesReturnKeyAutomatically
          submitBehavior="submit"
          onSubmitEditing={() => {
            if (canSend) {
              void handleSend();
            }
          }}
        />

        <View style={styles.toolbar}>
          <View style={styles.leftActions}>
            <Pressable onPress={() => void pickImage()} hitSlop={8} style={styles.iconBtn}>
              <ImagePlus size={18} color={colors.foregroundSubtle} />
            </Pressable>
            <Pressable
              onPress={onOpenModelPicker}
              testID="composer-model-pill"
              style={[styles.pillBtn, { backgroundColor: colors.surface, borderColor: colors.border }]}
            >
              <Cpu size={13} color={colors.foregroundSubtle} />
              <Text numberOfLines={1} style={[styles.pillText, { color: colors.foregroundSubtle }]}>
                {modelLabel || formatMsg(locale, 'mobile.chat.selectModel')}
              </Text>
            </Pressable>
          </View>

          <View style={styles.rightActions}>
            {keyboardVisible && (
              <Pressable
                onPress={Keyboard.dismiss}
                hitSlop={8}
                style={[styles.dismissKbBtn, { backgroundColor: colors.surface, borderColor: colors.border }]}
                accessibilityLabel="Hide keyboard"
              >
                <ChevronDown size={16} color={colors.foregroundSubtle} />
              </Pressable>
            )}

            {running && !canSend ? (
              <Pressable
                onPress={() => {
                  void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Warning).catch(() => {});
                  onAbort();
                }}
                style={[styles.sendBtn, { backgroundColor: colors.destructive }]}
                accessibilityLabel="Stop"
              >
                <Square size={14} color="#FFFFFF" fill="#FFFFFF" />
              </Pressable>
            ) : (
              <Pressable
                onPress={() => void handleSend()}
                disabled={!canSend}
                style={[
                  styles.sendBtn,
                  {
                    backgroundColor: canSend ? colors.primary : colors.tag,
                  },
                ]}
                accessibilityLabel="Send"
              >
                <ArrowUp size={17} color={canSend ? colors.primaryForeground : colors.foregroundSubtlest} />
              </Pressable>
            )}
          </View>
        </View>
      </View>
    </View>
  );
}

export function ApprovalBanner({
  locale,
  toolName,
  reason,
  command,
  onApprove,
  onDeny,
}: {
  locale: LocaleCode;
  toolName: string;
  reason?: string;
  command?: string;
  onApprove: () => void;
  onDeny: () => void;
}) {
  const colors = useTheme();
  return (
    <View
      style={[
        styles.approvalCard,
        { backgroundColor: colors.card, borderColor: colors.warning },
      ]}
    >
      <View style={styles.approvalHead}>
        <ShieldAlert size={16} color={colors.warning} />
        <Text style={[styles.approvalTitle, { color: colors.foreground }]}>
          {formatMsg(locale, 'mobile.chat.approvalRequired', { tool: toolName })}
        </Text>
      </View>
      {Boolean(reason) && (
        <Text style={[styles.approvalReason, { color: colors.foregroundSubtle }]}>{reason}</Text>
      )}
      {Boolean(command) && (
        <Text numberOfLines={3} style={[styles.approvalCmd, { color: colors.foreground, backgroundColor: colors.surface }]}>
          {command}
        </Text>
      )}
      <View style={styles.approvalBtns}>
        <Pressable
          onPress={() => {
            void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Error).catch(() => {});
            onDeny();
          }}
          style={[styles.approvalBtn, { borderColor: colors.borderStrong, backgroundColor: colors.surface }]}
        >
          <Text style={[styles.approvalBtnText, { color: colors.foreground }]}>
            {formatMsg(locale, 'mobile.chat.deny')}
          </Text>
        </Pressable>
        <Pressable
          onPress={() => {
            void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Success).catch(() => {});
            onApprove();
          }}
          style={[styles.approvalBtn, { backgroundColor: colors.primary, borderColor: colors.primary }]}
        >
          <Text style={[styles.approvalBtnText, { color: colors.primaryForeground }]}>
            {formatMsg(locale, 'mobile.chat.approve')}
          </Text>
        </Pressable>
      </View>
    </View>
  );
}

const styles = StyleSheet.create({
  outer: {
    borderTopWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: SPACING.md,
    paddingTop: SPACING.sm,
    paddingBottom: SPACING.sm,
    gap: 6,
  },
  attRow: {
    gap: 8,
  },
  attItem: {
    position: 'relative',
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    overflow: 'hidden',
  },
  attThumb: {
    width: 56,
    height: 56,
  },
  attRemove: {
    position: 'absolute',
    top: 2,
    right: 2,
    width: 18,
    height: 18,
    borderRadius: 9,
    alignItems: 'center',
    justifyContent: 'center',
  },
  contextStrip: {
    flexDirection: 'row',
    alignItems: 'center',
  },
  contextPill: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 10,
    paddingVertical: 5,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
    maxWidth: '100%',
  },
  contextPillText: {
    fontSize: 12,
    fontWeight: '600',
    flexShrink: 0,
  },
  contextPillWs: {
    fontSize: 12,
    flexShrink: 1,
  },
  box: {
    borderRadius: RADIUS.lg,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: SPACING.md,
    paddingTop: 10,
    paddingBottom: 8,
    gap: 8,
  },
  input: {
    fontSize: 15,
    lineHeight: 21,
    maxHeight: 120,
    minHeight: 24,
    padding: 0,
  },
  toolbar: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 8,
  },
  leftActions: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    flex: 1,
    minWidth: 0,
  },
  rightActions: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
  },
  dismissKbBtn: {
    width: 30,
    height: 30,
    borderRadius: 15,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  iconBtn: {
    width: 30,
    height: 30,
    borderRadius: 15,
    alignItems: 'center',
    justifyContent: 'center',
  },
  pillBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 10,
    paddingVertical: 5,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
    maxWidth: '82%',
  },
  pillText: {
    fontSize: 12,
  },
  sendBtn: {
    width: 32,
    height: 32,
    borderRadius: 16,
    alignItems: 'center',
    justifyContent: 'center',
  },
  approvalCard: {
    marginHorizontal: SPACING.md,
    marginBottom: SPACING.sm,
    borderRadius: RADIUS.md,
    borderWidth: 1,
    padding: SPACING.md,
    gap: 8,
  },
  approvalHead: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
  },
  approvalTitle: {
    fontSize: 14,
    fontWeight: '600',
  },
  approvalReason: {
    fontSize: 13,
    lineHeight: 18,
  },
  approvalCmd: {
    fontFamily: MONO_FONT,
    fontSize: 12,
    padding: 8,
    borderRadius: RADIUS.sm,
  },
  approvalBtns: {
    flexDirection: 'row',
    gap: 10,
  },
  approvalBtn: {
    flex: 1,
    height: 36,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  approvalBtnText: {
    fontSize: 14,
    fontWeight: '600',
  },
});
