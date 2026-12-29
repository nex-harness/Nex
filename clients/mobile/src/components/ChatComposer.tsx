import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  ActivityIndicator,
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
  Brain,
  ChevronDown,
  Cpu,
  FileText,
  Folder,
  Hash,
  ImagePlus,
  MessageSquare,
  Monitor,
  Shield,
  ShieldAlert,
  Sparkles,
  Square,
  X,
} from 'lucide-react-native';
import {
  buildComposerSlashCommands,
  clampEffortIndex,
  detectComposerAutocomplete,
  formatEffortLabel,
  formatMsg,
  resolveEffortLevels,
  type LocaleCode,
  type ModelMeta,
  type PluginRecord,
  type SessionRecord,
  type SkillRecord,
  type ThinkingEffort,
  type WorkflowRecord,
} from '@nex/shared';
import type { MobileComposerAttachment, MobilePermissionMode } from '@/store/useMobileStore';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

function baseName(p: string): string {
  const clean = p.replace(/[\\/]+$/, '');
  const idx = Math.max(clean.lastIndexOf('/'), clean.lastIndexOf('\\'));
  return idx >= 0 ? clean.slice(idx + 1) : clean;
}

function shortPermissionLabel(mode: MobilePermissionMode, locale: LocaleCode): string {
  if (mode === 'full_access') return formatMsg(locale, 'mobile.picker.modeShortFullAccess');
  if (mode === 'plan') return formatMsg(locale, 'mobile.picker.modeShortPlan');
  if (mode === 'read_only') return formatMsg(locale, 'mobile.picker.modeShortReadOnly');
  return formatMsg(locale, 'mobile.picker.modeShortInteractive');
}

export function ChatComposer({
  locale,
  running,
  keyboardVisible = false,
  modelLabel,
  selectedModel,
  thinkingEffort,
  permissionMode,
  runnerLabel,
  workspaceLabel,
  runnerOnline,
  sessions = [],
  activeSessionId = '',
  skills = [],
  plugins = [],
  workflows = [],
  onSearchWorkspaceFiles,
  onListWorkspaceWorkflows,
  onOpenModelPicker,
  onOpenRunnerWorkspacePicker,
  onSend,
  onAbort,
}: {
  locale: LocaleCode;
  running: boolean;
  keyboardVisible?: boolean;
  modelLabel: string;
  selectedModel?: ModelMeta;
  thinkingEffort: ThinkingEffort;
  permissionMode: MobilePermissionMode;
  runnerLabel: string;
  workspaceLabel: string;
  runnerOnline: boolean;
  sessions?: SessionRecord[];
  activeSessionId?: string;
  skills?: SkillRecord[];
  plugins?: PluginRecord[];
  workflows?: WorkflowRecord[];
  onSearchWorkspaceFiles?: (query: string) => Promise<string[]>;
  onListWorkspaceWorkflows?: () => Promise<WorkflowRecord[]>;
  onOpenModelPicker: () => void;
  onOpenRunnerWorkspacePicker: () => void;
  onSend: (text: string, attachments: MobileComposerAttachment[]) => Promise<void>;
  onAbort: () => void;
}) {
  const colors = useTheme();
  const [text, setText] = useState('');
  const [cursor, setCursor] = useState(0);
  const [attachments, setAttachments] = useState<MobileComposerAttachment[]>([]);
  const [acDismissed, setAcDismissed] = useState(false);
  const [mentionFiles, setMentionFiles] = useState<string[]>([]);
  const [mentionLoading, setMentionLoading] = useState(false);
  const [workspaceWorkflows, setWorkspaceWorkflows] = useState<WorkflowRecord[]>([]);
  const inputRef = useRef<React.ComponentRef<typeof TextInput> | null>(null);

  const canSend = text.trim().length > 0 || attachments.length > 0;

  // Compact effort & permission badge labels
  const effortLevels = useMemo(() => resolveEffortLevels(selectedModel), [selectedModel]);
  const effortShortLabel = useMemo(() => {
    if (effortLevels.length === 0) return '';
    const idx = clampEffortIndex(effortLevels, thinkingEffort);
    return formatEffortLabel(effortLevels[idx], locale);
  }, [effortLevels, thinkingEffort, locale]);
  const permShortLabel = useMemo(
    () => shortPermissionLabel(permissionMode, locale),
    [permissionMode, locale],
  );

  // Detect `/command`, `@file`, `#session` trigger at current cursor
  const acTrigger = useMemo(
    () => (acDismissed ? null : detectComposerAutocomplete(text, cursor)),
    [text, cursor, acDismissed],
  );

  // Load workspace-local `.nex/workflows/*` whenever `/` autocomplete opens
  useEffect(() => {
    if (acTrigger?.kind !== 'slash' || !onListWorkspaceWorkflows) return;
    let cancelled = false;
    void onListWorkspaceWorkflows()
      .then((list) => {
        if (!cancelled) setWorkspaceWorkflows(list || []);
      })
      .catch(() => {
        if (!cancelled) setWorkspaceWorkflows([]);
      });
    return () => {
      cancelled = true;
    };
  }, [acTrigger?.kind, onListWorkspaceWorkflows, runnerLabel, workspaceLabel]);

  // Debounced workspace file search when `@` trigger is active
  useEffect(() => {
    if (acTrigger?.kind !== 'mention' || !onSearchWorkspaceFiles) {
      setMentionFiles([]);
      setMentionLoading(false);
      return;
    }
    let cancelled = false;
    setMentionLoading(true);
    const timer = setTimeout(() => {
      void onSearchWorkspaceFiles(acTrigger.query)
        .then((files) => {
          if (!cancelled) {
            setMentionFiles((files || []).slice(0, 12));
            setMentionLoading(false);
          }
        })
        .catch(() => {
          if (!cancelled) {
            setMentionFiles([]);
            setMentionLoading(false);
          }
        });
    }, 120);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [acTrigger?.kind, acTrigger?.query, onSearchWorkspaceFiles]);

  const slashCommands = useMemo(
    () =>
      buildComposerSlashCommands({
        locale,
        plugins,
        workflows,
        workspaceWorkflows,
        skills,
      }),
    [locale, plugins, workflows, workspaceWorkflows, skills],
  );

  const filteredSlashCommands = useMemo(() => {
    if (acTrigger?.kind !== 'slash') return [];
    const q = acTrigger.query.toLowerCase();
    if (!q) return slashCommands.slice(0, 16);
    return slashCommands
      .filter(
        (c) =>
          c.command.toLowerCase().includes(q) ||
          c.description.toLowerCase().includes(q) ||
          c.badge.toLowerCase().includes(q),
      )
      .slice(0, 16);
  }, [acTrigger, slashCommands]);

  const filteredSessions = useMemo(() => {
    if (acTrigger?.kind !== 'session') return [];
    const q = acTrigger.query.toLowerCase();
    return sessions
      .filter((s) => s.id !== activeSessionId && !s.archived_at)
      .filter((s) => {
        if (!q) return true;
        return (
          (s.title || '').toLowerCase().includes(q) ||
          s.id.toLowerCase().includes(q) ||
          (s.workspace_path || '').toLowerCase().includes(q)
        );
      })
      .sort((a, b) => (b.updated_at || 0) - (a.updated_at || 0))
      .slice(0, 12);
  }, [acTrigger, sessions, activeSessionId]);

  const referencedSessionIds = useMemo(() => {
    const found: string[] = [];
    const re = /(?:^|\s)#(sess_[A-Za-z0-9_-]+)/g;
    let m: RegExpExecArray | null;
    while ((m = re.exec(text)) !== null) {
      if (!found.includes(m[1])) found.push(m[1]);
    }
    return found;
  }, [text]);

  const showAcPopover = Boolean(
    acTrigger &&
      ((acTrigger.kind === 'slash' && filteredSlashCommands.length > 0) ||
        (acTrigger.kind === 'mention' && (mentionFiles.length > 0 || mentionLoading)) ||
        acTrigger.kind === 'session'),
  );

  const applyAutocompleteChoice = (insertValue: string) => {
    if (!acTrigger) return;
    void Haptics.selectionAsync().catch(() => {});
    const nextText =
      text.slice(0, acTrigger.replaceStart) + insertValue + text.slice(acTrigger.replaceEnd);
    const nextCursor = acTrigger.replaceStart + insertValue.length;
    setText(nextText);
    setCursor(nextCursor);
    setAcDismissed(false);
    requestAnimationFrame(() => {
      inputRef.current?.focus();
    });
  };

  const removeSessionRef = (refId: string) => {
    const next = text
      .replace(new RegExp(`(^|\\s)#${refId}(?=\\s|$)`, 'g'), '$1')
      .replace(/\s{2,}/g, ' ')
      .trimStart();
    setText(next);
    setCursor(next.length);
  };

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
    setCursor(0);
    setAttachments([]);
    setAcDismissed(false);
    Keyboard.dismiss();
    await onSend(payloadText, payloadAtts);
  };

  const permTint =
    permissionMode === 'full_access'
      ? colors.warning
      : permissionMode === 'plan'
        ? colors.brandBlue
        : permissionMode === 'read_only'
          ? colors.success
          : colors.foregroundSubtle;

  return (
    <View style={[styles.outer, { borderTopColor: colors.border, backgroundColor: colors.background }]}>
      {/* Inline autocomplete popover above composer (`/` commands, `@` files, `#` sessions) */}
      {showAcPopover && acTrigger && (
        <View
          testID="mobile-composer-autocomplete"
          style={[
            styles.acPopover,
            { backgroundColor: colors.surfaceElevated, borderColor: colors.borderStrong },
          ]}
        >
          <View style={[styles.acHeader, { borderBottomColor: colors.border }]}>
            <Text style={[styles.acHeaderText, { color: colors.foregroundSubtlest }]}>
              {acTrigger.kind === 'slash'
                ? '/ Commands'
                : acTrigger.kind === 'mention'
                  ? '@ Files'
                  : '# Sessions'}
            </Text>
            <Pressable onPress={() => setAcDismissed(true)} hitSlop={8}>
              <X size={14} color={colors.foregroundSubtlest} />
            </Pressable>
          </View>
          <ScrollView
            style={styles.acScroll}
            keyboardShouldPersistTaps="always"
            showsVerticalScrollIndicator={false}
          >
            {acTrigger.kind === 'slash' ? (
              filteredSlashCommands.map((cmd) => (
                <Pressable
                  key={cmd.command}
                  onPress={() => applyAutocompleteChoice(cmd.insertText)}
                  style={({ pressed }) => [
                    styles.acRow,
                    pressed && { backgroundColor: colors.surface },
                  ]}
                >
                  <Sparkles size={13} color={colors.brandBlue} />
                  <Text style={[styles.acCmd, { color: colors.brandBlue }]}>{cmd.command}</Text>
                  <Text
                    numberOfLines={1}
                    style={[styles.acDesc, { color: colors.foregroundSubtle }]}
                  >
                    {cmd.description}
                  </Text>
                  <View style={[styles.acBadge, { backgroundColor: colors.surface }]}>
                    <Text style={[styles.acBadgeText, { color: colors.foregroundSubtlest }]}>
                      {cmd.badge}
                    </Text>
                  </View>
                </Pressable>
              ))
            ) : acTrigger.kind === 'session' ? (
              filteredSessions.length === 0 ? (
                <Text style={[styles.acEmpty, { color: colors.foregroundSubtlest }]}>
                  {formatMsg(locale, 'chat.noOtherSessionsToReference')}
                </Text>
              ) : (
                filteredSessions.map((sess) => {
                  const folder = sess.workspace_path ? baseName(sess.workspace_path) : '';
                  return (
                    <Pressable
                      key={sess.id}
                      onPress={() => applyAutocompleteChoice(`#${sess.id} `)}
                      style={({ pressed }) => [
                        styles.acRow,
                        pressed && { backgroundColor: colors.surface },
                      ]}
                    >
                      <MessageSquare size={14} color={colors.brandBlue} />
                      <Text
                        numberOfLines={1}
                        style={[styles.acMainText, { color: colors.foreground }]}
                      >
                        {sess.title || sess.id}
                      </Text>
                      {Boolean(folder) && (
                        <View style={[styles.acBadge, { backgroundColor: colors.surface }]}>
                          <Text
                            numberOfLines={1}
                            style={[styles.acBadgeText, { color: colors.foregroundSubtlest }]}
                          >
                            {folder}
                          </Text>
                        </View>
                      )}
                    </Pressable>
                  );
                })
              )
            ) : mentionLoading && mentionFiles.length === 0 ? (
              <View style={styles.acLoading}>
                <ActivityIndicator size="small" color={colors.foregroundSubtle} />
                <Text style={[styles.acEmpty, { color: colors.foregroundSubtlest }]}>
                  {formatMsg(locale, 'chat.searchingFiles')}
                </Text>
              </View>
            ) : (
              mentionFiles.map((relPath) => {
                const fname = baseName(relPath);
                const dir = relPath.includes('/')
                  ? relPath.slice(0, relPath.lastIndexOf('/'))
                  : '';
                return (
                  <Pressable
                    key={relPath}
                    onPress={() => applyAutocompleteChoice(`@${relPath} `)}
                    style={({ pressed }) => [
                      styles.acRow,
                      pressed && { backgroundColor: colors.surface },
                    ]}
                  >
                    <FileText size={14} color={colors.foregroundSubtle} />
                    <Text style={[styles.acFileName, { color: colors.foreground }]}>{fname}</Text>
                    {Boolean(dir) && (
                      <Text
                        numberOfLines={1}
                        style={[styles.acFileDir, { color: colors.foregroundSubtlest }]}
                      >
                        {dir}
                      </Text>
                    )}
                  </Pressable>
                );
              })
            )}
          </ScrollView>
        </View>
      )}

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

      {referencedSessionIds.length > 0 && (
        <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={styles.refRow}>
          {referencedSessionIds.map((refId) => {
            const target = sessions.find((s) => s.id === refId);
            return (
              <View
                key={refId}
                style={[
                  styles.refChip,
                  { backgroundColor: colors.surface, borderColor: colors.brandBlue },
                ]}
              >
                <Hash size={11} color={colors.brandBlue} />
                <Text numberOfLines={1} style={[styles.refChipText, { color: colors.brandBlue }]}>
                  {target?.title || refId}
                </Text>
                <Pressable onPress={() => removeSessionRef(refId)} hitSlop={6}>
                  <X size={11} color={colors.brandBlue} />
                </Pressable>
              </View>
            );
          })}
        </ScrollView>
      )}

      {/* Context strip: Runner/Workspace (left) + concise Effort & Permission status (right) */}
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

        <Pressable
          onPress={onOpenModelPicker}
          testID="composer-effort-perm-pill"
          style={[
            styles.modeBadgePill,
            { backgroundColor: colors.surface, borderColor: colors.border },
          ]}
        >
          {Boolean(effortShortLabel) && (
            <>
              <Brain size={11} color={colors.foregroundSubtle} />
              <Text style={[styles.modeBadgeText, { color: colors.foreground }]}>
                {effortShortLabel}
              </Text>
              <Text style={{ color: colors.foregroundSubtlest, fontSize: 10 }}>·</Text>
            </>
          )}
          <Shield size={11} color={permTint} />
          <Text style={[styles.modeBadgeText, { color: permTint }]}>{permShortLabel}</Text>
        </Pressable>
      </View>

      <View style={[styles.box, { backgroundColor: colors.input, borderColor: colors.borderStrong }]}>
        <TextInput
          ref={inputRef}
          value={text}
          onChangeText={(next) => {
            setText(next);
            setCursor(next.length);
            setAcDismissed(false);
          }}
          onSelectionChange={(e) => {
            setCursor(e.nativeEvent.selection.end);
          }}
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
  approvalDirectory,
  approvalScopeKind,
  approvalScopeLabel,
  approvalWarning,
  canSwitchToFullAccess,
  onApprove,
  onApproveDirectory,
  onApproveScope,
  onApproveFullAccess,
  onDeny,
}: {
  locale: LocaleCode;
  toolName: string;
  reason?: string;
  command?: string;
  /** Real directory write/edit calls may inherit for this session; empty hides the directory grant. */
  approvalDirectory?: string;
  /** Optional Runner-computed session scope grant (workspace edits, bash command prefix, tool, or ACP always). */
  approvalScopeKind?: 'workspace_edits' | 'command_prefix' | 'tool' | 'acp_always';
  approvalScopeLabel?: string;
  /** Optional high-risk warning produced by the Runner deterministic bash policy. */
  approvalWarning?: string;
  /** Only true when the Runner can honour an in-flight switch to full access. */
  canSwitchToFullAccess?: boolean;
  onApprove: () => void;
  /** Optional: approve this call and allow write/edit inside the directory for the session. */
  onApproveDirectory?: () => void;
  /** Optional: approve this call and grant the Runner-computed session scope. */
  onApproveScope?: () => void;
  /** Optional: approve this call and switch the session to full access (web parity). */
  onApproveFullAccess?: () => void;
  onDeny: () => void;
}) {
  const colors = useTheme();
  const directory = approvalDirectory || '';
  const warning = approvalWarning || '';
  const scopeCopy = (() => {
    if (!approvalScopeKind || !approvalScopeLabel) return null;
    switch (approvalScopeKind) {
      case 'command_prefix':
        return {
          button: formatMsg(locale, 'chat.permission.allowCommandPrefix', { scope: approvalScopeLabel }),
          hint: formatMsg(locale, 'chat.permission.commandPrefixScope', { scope: approvalScopeLabel }),
        };
      case 'workspace_edits':
        return {
          button: formatMsg(locale, 'chat.permission.allowWorkspaceEdits'),
          hint: formatMsg(locale, 'chat.permission.workspaceEditsScope', { dir: approvalScopeLabel }),
        };
      case 'acp_always':
        return {
          button: formatMsg(locale, 'chat.permission.allowAcpAlways', { scope: approvalScopeLabel }),
          hint: formatMsg(locale, 'chat.permission.acpAlwaysScope', { scope: approvalScopeLabel }),
        };
      case 'tool':
        return {
          button: formatMsg(locale, 'chat.permission.allowTool', { scope: approvalScopeLabel }),
          hint: formatMsg(locale, 'chat.permission.toolScope', { scope: approvalScopeLabel }),
        };
      default:
        return null;
    }
  })();

  return (
    <View
      style={[
        styles.approvalCard,
        { backgroundColor: colors.card, borderColor: warning ? colors.destructive : colors.warning },
      ]}
    >
      <View style={styles.approvalHead}>
        <ShieldAlert size={16} color={warning ? colors.destructive : colors.warning} />
        <Text style={[styles.approvalTitle, { color: colors.foreground }]}>
          {formatMsg(locale, 'mobile.chat.approvalRequired', { tool: toolName })}
        </Text>
      </View>
      {Boolean(warning) && (
        <Text testID="approval-warning" style={[styles.approvalReason, { color: colors.destructive }]}>
          {formatMsg(locale, 'chat.permission.highRiskWarning', { reason: warning })}
        </Text>
      )}
      {Boolean(reason) && (
        <Text style={[styles.approvalReason, { color: colors.foregroundSubtle }]}>{reason}</Text>
      )}
      {Boolean(command) && (
        <Text numberOfLines={3} style={[styles.approvalCmd, { color: colors.foreground, backgroundColor: colors.surface }]}>
          {command}
        </Text>
      )}
      {Boolean(directory) && (
        <Text style={[styles.approvalReason, { color: colors.foregroundSubtle }]}>
          {formatMsg(locale, 'chat.permission.directoryScope', { dir: directory })}
        </Text>
      )}
      {Boolean(scopeCopy) && (
        <Text testID="approval-scope-hint" style={[styles.approvalReason, { color: colors.foregroundSubtle }]}>
          {scopeCopy!.hint}
        </Text>
      )}
      <View style={styles.approvalBtns}>
        <Pressable
          testID="approval-deny-btn"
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
          testID="approval-approve-once-btn"
          onPress={() => {
            void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Success).catch(() => {});
            onApprove();
          }}
          style={[styles.approvalBtn, { backgroundColor: colors.primary, borderColor: colors.primary }]}
        >
          <Text style={[styles.approvalBtnText, { color: colors.primaryForeground }]}>
            {formatMsg(locale, 'chat.permission.allowOnce')}
          </Text>
        </Pressable>
      </View>
      {Boolean(directory) && onApproveDirectory && (
        <Pressable
          testID="approval-directory-btn"
          onPress={() => {
            void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Success).catch(() => {});
            onApproveDirectory();
          }}
          style={[styles.approvalBtn, { flex: 0, marginTop: 8, borderColor: colors.borderStrong, backgroundColor: colors.surface }]}
        >
          <Text style={[styles.approvalBtnText, { color: colors.foreground }]}>
            {formatMsg(locale, 'chat.permission.allowDirectory')}
          </Text>
        </Pressable>
      )}
      {Boolean(scopeCopy) && onApproveScope && (
        <Pressable
          testID="approval-scope-btn"
          onPress={() => {
            void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Success).catch(() => {});
            onApproveScope();
          }}
          style={[styles.approvalBtn, { flex: 0, marginTop: 8, borderColor: colors.borderStrong, backgroundColor: colors.surface }]}
        >
          <Text style={[styles.approvalBtnText, { color: colors.foreground }]}>
            {scopeCopy!.button}
          </Text>
        </Pressable>
      )}
      {canSwitchToFullAccess === true && onApproveFullAccess && (
        <Pressable
          testID="approval-full-access-btn"
          onPress={() => {
            void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Success).catch(() => {});
            onApproveFullAccess();
          }}
          style={[styles.approvalBtn, { flex: 0, marginTop: 8, borderColor: colors.borderStrong, backgroundColor: colors.surface }]}
        >
          <Text style={[styles.approvalBtnText, { color: colors.foreground }]}>
            {formatMsg(locale, 'modal.allowAndSwitchToFull')}
          </Text>
        </Pressable>
      )}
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
  acPopover: {
    borderRadius: RADIUS.lg,
    borderWidth: StyleSheet.hairlineWidth,
    maxHeight: 220,
    overflow: 'hidden',
  },
  acHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: 12,
    paddingVertical: 6,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  acHeaderText: {
    fontSize: 11,
    fontWeight: '600',
    letterSpacing: 0.3,
  },
  acScroll: {
    maxHeight: 186,
  },
  acRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 12,
    paddingVertical: 10,
  },
  acCmd: {
    fontFamily: MONO_FONT,
    fontSize: 13,
    fontWeight: '600',
    flexShrink: 0,
  },
  acDesc: {
    fontSize: 12,
    flex: 1,
    minWidth: 0,
  },
  acMainText: {
    fontSize: 13.5,
    fontWeight: '500',
    flex: 1,
    minWidth: 0,
  },
  acFileName: {
    fontFamily: MONO_FONT,
    fontSize: 13,
    fontWeight: '600',
    flexShrink: 0,
  },
  acFileDir: {
    fontFamily: MONO_FONT,
    fontSize: 11.5,
    flex: 1,
    minWidth: 0,
  },
  acBadge: {
    borderRadius: RADIUS.sm,
    paddingHorizontal: 6,
    paddingVertical: 2,
    maxWidth: 90,
  },
  acBadgeText: {
    fontSize: 10.5,
    fontWeight: '500',
  },
  acLoading: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 12,
    paddingVertical: 12,
  },
  acEmpty: {
    fontSize: 12.5,
    paddingHorizontal: 12,
    paddingVertical: 10,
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
  refRow: {
    gap: 6,
  },
  refChip: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    maxWidth: 210,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 9,
    paddingVertical: 4,
  },
  refChipText: {
    fontSize: 11.5,
    fontWeight: '600',
    flexShrink: 1,
  },
  contextStrip: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 8,
  },
  contextPill: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 5,
    paddingHorizontal: 10,
    paddingVertical: 5,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
    flexShrink: 1,
    minWidth: 0,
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
  modeBadgePill: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: 9,
    paddingVertical: 5,
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
    flexShrink: 0,
  },
  modeBadgeText: {
    fontSize: 11.5,
    fontWeight: '600',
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
    flex: 1,
  },
  approvalReason: {
    fontSize: 13,
  },
  approvalCmd: {
    fontFamily: MONO_FONT,
    fontSize: 12,
    padding: SPACING.sm,
    borderRadius: RADIUS.sm,
  },
  approvalBtns: {
    flexDirection: 'row',
    gap: 8,
    marginTop: 4,
  },
  approvalBtn: {
    flex: 1,
    height: 38,
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  approvalBtnText: {
    fontSize: 14,
    fontWeight: '600',
  },
});
