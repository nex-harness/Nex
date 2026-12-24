import React, { useMemo, useState } from 'react';
import {
  ActivityIndicator,
  Image,
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import {
  AlertCircle,
  ChevronRight,
  FileCode2,
  Globe,
  Search,
  Sparkles,
  Terminal,
  Wrench,
  X,
} from 'lucide-react-native';
import {
  buildTurnTimeline,
  extractToolCommand,
  extractToolFilePath,
  extractToolPattern,
  extractToolSummary,
  extractToolTodos,
  extractToolUrl,
  normalizeToolName,
  partitionTurnTimeline,
  resolveToolDiffInfo,
  formatMsg,
  type ChatTurnItem,
  type LocaleCode,
  type ToolCallCard,
  type TurnProcessSummary,
  type TurnTimelineNode,
} from '@nex/shared';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';
import { useResponsiveLayout } from '@/theme/useResponsiveLayout';
import { NativeMarkdown } from './NativeMarkdown';

function parseToolArgs(tc: ToolCallCard): Record<string, unknown> {
  try {
    return JSON.parse(tc.argsText || '{}') as Record<string, unknown>;
  } catch {
    return {};
  }
}

function shortPath(raw: string): string {
  const parts = raw.split(/[\\/]/).filter(Boolean);
  return parts.length <= 2 ? raw : parts.slice(-2).join('/');
}

function summarizeTool(tc: ToolCallCard): { label: string; detail: string } {
  const a = parseToolArgs(tc);
  const name = normalizeToolName(tc.name);
  if (name === 'bash') {
    const cmd = extractToolCommand(a).split('\n')[0] || '';
    return { label: tc.status === 'running' ? 'Running' : 'Ran', detail: cmd };
  }
  if (name === 'read') {
    return { label: 'Read', detail: shortPath(extractToolFilePath(a)) };
  }
  if (name === 'edit' || name === 'write') {
    return {
      label: name === 'edit' ? 'Edited' : 'Wrote',
      detail: shortPath(extractToolFilePath(a)),
    };
  }
  if (name === 'grep' || name === 'glob' || name === 'websearch') {
    return { label: 'Search', detail: extractToolPattern(a, name) };
  }
  if (name === 'webfetch') {
    return { label: 'Fetch', detail: extractToolUrl(a) };
  }
  if (name === 'todo_write' || name === 'todo_read') {
    const todos = extractToolTodos(a) || [];
    const done = todos.filter((t) => t.status === 'completed').length;
    const active = todos.find((t) => t.status === 'in_progress') || todos[0];
    return {
      label: 'Updated plan',
      detail: active?.content ? `${active.content}${todos.length > 0 ? ` (${done}/${todos.length})` : ''}` : '',
    };
  }
  if (name === 'browser') {
    const act = String(a.action || '');
    const target = String(a.url || a.selector || a.ref || '');
    return { label: `Browser ${act}`.trim(), detail: target };
  }
  return { label: name || tc.name, detail: extractToolSummary(a) };
}

function ToolRow({
  tc,
  onOpenImage,
}: {
  tc: ToolCallCard;
  onOpenImage?: (src: string) => void;
}) {
  const colors = useTheme();
  const [manualOpen, setManualOpen] = useState<boolean | null>(null);
  const open = manualOpen ?? tc.status === 'error';
  const { label, detail } = useMemo(() => summarizeTool(tc), [tc]);
  const toolName = normalizeToolName(tc.name);
  const diffInfo = useMemo(() => resolveToolDiffInfo(tc), [tc]);

  const Icon =
    toolName === 'bash'
      ? Terminal
      : toolName === 'read' || toolName === 'edit' || toolName === 'write'
        ? FileCode2
        : toolName === 'grep' || toolName === 'glob'
          ? Search
          : toolName === 'browser' || toolName === 'websearch' || toolName === 'webfetch'
            ? Globe
            : Wrench;

  const images = useMemo(() => {
    return (tc.images || [])
      .map((img) => img.image_url || (img.data_b64 ? `data:${img.mime_type || 'image/png'};base64,${img.data_b64}` : ''))
      .filter(Boolean);
  }, [tc.images]);

  const output = tc.finalOutput || tc.streamOutput || '';

  return (
    <View style={styles.toolWrapper}>
      <Pressable
        onPress={() => setManualOpen((prev) => !(prev ?? tc.status === 'error'))}
        style={styles.disclosureHeader}
      >
        {tc.status === 'running' ? (
          <ActivityIndicator size="small" color={colors.foregroundSubtle} style={styles.tinySpinner} />
        ) : tc.status === 'error' ? (
          <AlertCircle size={14} color={colors.destructive} />
        ) : (
          <Icon size={14} color={colors.foregroundSubtlest} />
        )}
        <Text
          numberOfLines={1}
          style={[
            styles.disclosureTitle,
            { color: tc.status === 'error' ? colors.destructive : colors.foregroundSubtle },
          ]}
        >
          {label}
          {detail ? `  ${detail}` : ''}
        </Text>
        {(diffInfo.additions || diffInfo.deletions) ? (
          <View style={styles.diffBadges}>
            {Boolean(diffInfo.additions) && (
              <Text style={[styles.diffAdd, { color: colors.diffAddedFg }]}>+{diffInfo.additions}</Text>
            )}
            {Boolean(diffInfo.deletions) && (
              <Text style={[styles.diffDel, { color: colors.diffRemovedFg }]}>-{diffInfo.deletions}</Text>
            )}
          </View>
        ) : null}
        <ChevronRight
          size={14}
          color={colors.foregroundSubtlest}
          style={open ? styles.chevronOpen : undefined}
        />
      </Pressable>

      {images.length > 0 && (
        <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={styles.thumbRow}>
          {images.map((src, idx) => (
            <Pressable
              key={idx}
              onPress={() => onOpenImage?.(src)}
              style={[styles.thumbCard, { borderColor: colors.border, backgroundColor: colors.card }]}
            >
              <Image source={{ uri: src }} style={styles.thumbImg} resizeMode="cover" />
            </Pressable>
          ))}
        </ScrollView>
      )}

      {open && (
        <View
          style={[
            styles.toolDetailBox,
            {
              backgroundColor: colors.card,
              borderColor: tc.status === 'error' ? colors.destructive : colors.border,
            },
          ]}
        >
          {diffInfo.diff ? (
            <ScrollView horizontal showsHorizontalScrollIndicator={false}>
              <Text selectable style={[styles.monoDetail, { color: colors.foreground }]}>
                {diffInfo.diff}
              </Text>
            </ScrollView>
          ) : (
            <ScrollView horizontal showsHorizontalScrollIndicator={false}>
              <Text selectable style={[styles.monoDetail, { color: colors.foregroundSubtle }]}>
                {output || tc.argsText || '(empty)'}
              </Text>
            </ScrollView>
          )}
        </View>
      )}
    </View>
  );
}

function ThinkingRow({
  node,
  locale,
  defaultExpanded,
}: {
  node: Extract<TurnTimelineNode, { kind: 'thinking' }>;
  locale: LocaleCode;
  defaultExpanded: boolean;
}) {
  const colors = useTheme();
  const isStreaming = Boolean(node.streaming);
  const [manualOpen, setManualOpen] = useState<boolean | null>(null);
  const open = manualOpen !== null ? manualOpen : defaultExpanded || isStreaming;

  const durationSec = useMemo(() => {
    if (!node.startedAt || !node.endedAt || node.endedAt <= node.startedAt) return 0;
    return Math.max(1, Math.round((node.endedAt - node.startedAt) / 1000));
  }, [node.startedAt, node.endedAt]);

  const headerLabel = isStreaming
    ? formatMsg(locale, 'chat.thinking')
    : durationSec > 0
      ? formatMsg(locale, 'chat.thoughtForSeconds', { seconds: durationSec })
      : formatMsg(locale, 'chat.thoughtProcess');

  const previewLine = useMemo(() => {
    const lines = node.text
      .split('\n')
      .map((l) => l.trim())
      .filter(Boolean);
    return lines[lines.length - 1] || '';
  }, [node.text]);

  return (
    <View style={styles.disclosureWrapper} testID="mobile-thinking-disclosure">
      <Pressable
        onPress={() => setManualOpen((prev) => !(prev !== null ? prev : defaultExpanded || isStreaming))}
        style={styles.disclosureHeader}
      >
        {isStreaming ? (
          <ActivityIndicator size="small" color={colors.foregroundSubtle} style={styles.tinySpinner} />
        ) : (
          <Sparkles size={14} color={colors.foregroundSubtlest} />
        )}
        <Text style={[styles.disclosureLabel, { color: colors.foregroundSubtle }]}>{headerLabel}</Text>
        <ChevronRight
          size={14}
          color={colors.foregroundSubtlest}
          style={open ? styles.chevronOpen : undefined}
        />
        {!open && Boolean(previewLine) && (
          <Text numberOfLines={1} style={[styles.previewText, { color: colors.foregroundSubtlest }]}>
            {previewLine}
          </Text>
        )}
      </Pressable>
      {open && (
        <View style={[styles.thinkingBody, { borderLeftColor: colors.borderStrong }]}>
          <Text selectable style={[styles.thinkingText, { color: colors.foregroundSubtle }]}>
            {node.text}
          </Text>
        </View>
      )}
    </View>
  );
}

function ExploreGroupRow({
  tools,
  locale,
  onOpenImage,
}: {
  tools: ToolCallCard[];
  locale: LocaleCode;
  onOpenImage?: (src: string) => void;
}) {
  const colors = useTheme();
  const [open, setOpen] = useState(false);

  const summary = useMemo(() => {
    let reads = 0;
    let searches = 0;
    let other = 0;
    for (const tc of tools) {
      const name = normalizeToolName(tc.name);
      if (name === 'read') reads++;
      else if (name === 'grep' || name === 'glob' || name === 'websearch') searches++;
      else other++;
    }
    const parts: string[] = [];
    if (reads > 0) parts.push(formatMsg(locale, 'chat.explore.reads', { count: reads }));
    if (searches > 0) parts.push(formatMsg(locale, 'chat.explore.searches', { count: searches }));
    if (other > 0) parts.push(formatMsg(locale, 'chat.explore.other', { count: other }));
    return parts.join(', ');
  }, [tools, locale]);

  if (tools.length === 1) {
    return <ToolRow tc={tools[0]} onOpenImage={onOpenImage} />;
  }

  const running = tools.some((tc) => tc.status === 'running');

  return (
    <View style={styles.disclosureWrapper} testID="mobile-explore-group">
      <Pressable onPress={() => setOpen((v) => !v)} style={styles.disclosureHeader}>
        {running ? (
          <ActivityIndicator size="small" color={colors.foregroundSubtle} style={styles.tinySpinner} />
        ) : (
          <Search size={14} color={colors.foregroundSubtlest} />
        )}
        <Text style={[styles.disclosureLabel, { color: colors.foregroundSubtle }]}>
          {formatMsg(locale, running ? 'chat.exploring' : 'chat.explored')}
        </Text>
        {Boolean(summary) && (
          <Text numberOfLines={1} style={[styles.previewText, { color: colors.foregroundSubtlest }]}>
            {summary}
          </Text>
        )}
        <ChevronRight
          size={14}
          color={colors.foregroundSubtlest}
          style={open ? styles.chevronOpen : undefined}
        />
      </Pressable>
      {open && (
        <View style={[styles.groupBody, { borderLeftColor: colors.borderStrong }]}>
          {tools.map((tc) => (
            <ToolRow key={tc.id} tc={tc} onOpenImage={onOpenImage} />
          ))}
        </View>
      )}
    </View>
  );
}

function BrowserGroupCard({
  tools,
  locale,
  onOpenImage,
}: {
  tools: ToolCallCard[];
  locale: LocaleCode;
  onOpenImage?: (src: string) => void;
}) {
  const colors = useTheme();
  const hasError = tools.some((tc) => tc.status === 'error');
  const [manualOpen, setManualOpen] = useState<boolean | null>(null);
  const open = manualOpen ?? hasError;

  const latestUrl = useMemo(() => {
    for (let i = tools.length - 1; i >= 0; i--) {
      const a = parseToolArgs(tools[i]);
      if (typeof a.url === 'string' && a.url.trim()) return a.url.trim();
    }
    return '';
  }, [tools]);

  const images = useMemo(() => {
    const out: string[] = [];
    for (const tc of tools) {
      for (const img of tc.images || []) {
        const src = img.image_url || (img.data_b64 ? `data:${img.mime_type || 'image/png'};base64,${img.data_b64}` : '');
        if (src) out.push(src);
      }
    }
    return out;
  }, [tools]);

  if (tools.length === 1) {
    return <ToolRow tc={tools[0]} onOpenImage={onOpenImage} />;
  }

  const running = tools.some((tc) => tc.status === 'running');

  return (
    <View
      testID="mobile-browser-group"
      style={[styles.browserCard, { backgroundColor: colors.surface, borderColor: colors.border }]}
    >
      <Pressable
        onPress={() => setManualOpen((prev) => !(prev ?? hasError))}
        style={styles.disclosureHeader}
      >
        {running ? (
          <ActivityIndicator size="small" color={colors.foregroundSubtle} style={styles.tinySpinner} />
        ) : (
          <Globe size={14} color={colors.foregroundSubtlest} />
        )}
        <Text style={[styles.disclosureLabel, { color: colors.foreground }]}>
          {formatMsg(locale, running ? 'tool.browsing' : 'tool.browser')}
        </Text>
        <View style={[styles.stepBadge, { backgroundColor: colors.tag }]}>
          <Text style={[styles.stepBadgeText, { color: colors.foregroundSubtle }]}>
            {formatMsg(locale, 'chat.browser.steps', { count: tools.length })}
          </Text>
        </View>
        {Boolean(latestUrl) && (
          <Text numberOfLines={1} style={[styles.monoPreview, { color: colors.foregroundSubtlest }]}>
            {latestUrl}
          </Text>
        )}
        <ChevronRight
          size={14}
          color={colors.foregroundSubtlest}
          style={open ? styles.chevronOpen : undefined}
        />
      </Pressable>

      {!open && images.length > 0 && (
        <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={styles.thumbRow}>
          {images.map((src, idx) => (
            <Pressable
              key={idx}
              onPress={() => onOpenImage?.(src)}
              style={[styles.thumbCard, { borderColor: colors.border, backgroundColor: colors.card }]}
            >
              <Image source={{ uri: src }} style={styles.thumbImg} resizeMode="cover" />
            </Pressable>
          ))}
        </ScrollView>
      )}

      {open && (
        <View style={[styles.browserBody, { borderTopColor: colors.border }]}>
          {tools.map((tc) => (
            <ToolRow key={tc.id} tc={tc} onOpenImage={onOpenImage} />
          ))}
        </View>
      )}
    </View>
  );
}

function renderMobileTimelineNode(
  node: TurnTimelineNode,
  locale: LocaleCode,
  expandThinking: boolean,
  onOpenImage?: (src: string) => void,
) {
  if (node.kind === 'thinking') {
    return (
      <ThinkingRow
        key={node.id}
        node={node}
        locale={locale}
        defaultExpanded={expandThinking}
      />
    );
  }
  if (node.kind === 'text') {
    return (
      <View key={node.id} testID="mobile-assistant-prose">
        <NativeMarkdown content={node.text} />
      </View>
    );
  }
  if (node.kind === 'explore_group') {
    return (
      <ExploreGroupRow
        key={node.id}
        tools={node.tools}
        locale={locale}
        onOpenImage={onOpenImage}
      />
    );
  }
  if (node.kind === 'browser_group') {
    return (
      <BrowserGroupCard
        key={node.id}
        tools={node.tools}
        locale={locale}
        onOpenImage={onOpenImage}
      />
    );
  }
  return <ToolRow key={node.id} tc={node.tool} onOpenImage={onOpenImage} />;
}

function ProcessSummaryPill({
  summary,
  locale,
  labelOverride,
  onPress,
}: {
  summary: TurnProcessSummary;
  locale: LocaleCode;
  labelOverride?: string;
  onPress: () => void;
}) {
  const colors = useTheme();
  const primaryLabel =
    labelOverride ||
    (summary.running
      ? formatMsg(locale, 'chat.process.workingSteps', { count: summary.stepCount })
      : summary.toolCount === 0
        ? summary.thinkingSec > 0
          ? formatMsg(locale, 'chat.process.thoughtOnly', { sec: summary.thinkingSec })
          : formatMsg(locale, 'chat.process.thoughtBrief')
        : summary.stepCount === 1
          ? formatMsg(locale, 'chat.process.completedStep')
          : formatMsg(locale, 'chat.process.completedSteps', { count: summary.stepCount }));

  return (
    <Pressable
      onPress={onPress}
      testID="mobile-process-pill"
      style={[
        styles.processPill,
        {
          backgroundColor: summary.hasError ? colors.destructiveSurface : colors.surface,
          borderColor: summary.hasError ? colors.destructive : colors.border,
        },
      ]}
    >
      {summary.running ? (
        <ActivityIndicator size="small" color={colors.foregroundSubtle} style={styles.tinySpinner} />
      ) : summary.hasError ? (
        <AlertCircle size={14} color={colors.destructive} />
      ) : (
        <Sparkles size={14} color={colors.foregroundSubtle} />
      )}
      <Text
        numberOfLines={1}
        style={[
          styles.processPillTitle,
          { color: summary.hasError ? colors.destructive : colors.foregroundSubtle },
        ]}
      >
        {primaryLabel}
      </Text>
      {summary.editedFiles > 0 && (
        <Text numberOfLines={1} style={[styles.processPillMeta, { color: colors.foregroundSubtlest }]}>
          ·{' '}
          {summary.editedFiles === 1
            ? formatMsg(locale, 'chat.process.editedFile')
            : formatMsg(locale, 'chat.process.editedFiles', { count: summary.editedFiles })}
        </Text>
      )}
      {(summary.additions > 0 || summary.deletions > 0) && (
        <View style={styles.diffBadges}>
          {summary.additions > 0 && (
            <Text style={[styles.diffAdd, { color: colors.diffAddedFg }]}>+{summary.additions}</Text>
          )}
          {summary.deletions > 0 && (
            <Text style={[styles.diffDel, { color: colors.diffRemovedFg }]}>-{summary.deletions}</Text>
          )}
        </View>
      )}
      {summary.thinkingSec > 0 && summary.toolCount > 0 && !labelOverride && (
        <Text style={[styles.processPillMeta, { color: colors.foregroundSubtlest }]}>
          · {summary.thinkingSec}s
        </Text>
      )}
      <ChevronRight size={14} color={colors.foregroundSubtlest} />
    </Pressable>
  );
}

function ProcessDetailSheet({
  visible,
  onClose,
  nodes,
  summary,
  locale,
  onOpenImage,
}: {
  visible: boolean;
  onClose: () => void;
  nodes: TurnTimelineNode[];
  summary: TurnProcessSummary;
  locale: LocaleCode;
  onOpenImage?: (src: string) => void;
}) {
  const colors = useTheme();
  const layout = useResponsiveLayout();
  if (!visible) return null;

  return (
    <Modal visible transparent animationType="slide" onRequestClose={onClose}>
      <View style={[styles.sheetOverlay, layout.isTablet && styles.sheetOverlayTablet]}>
        <Pressable style={styles.sheetBackdrop} onPress={onClose} />
        <View
          style={[
            styles.sheetCard,
            layout.isTablet && styles.sheetCardTablet,
            { backgroundColor: colors.surfaceElevated, borderColor: colors.borderStrong },
          ]}
        >
          <View style={[styles.sheetHeader, { borderBottomColor: colors.border }]}>
            <View style={{ flex: 1 }}>
              <Text style={[styles.sheetTitle, { color: colors.foreground }]}>
                {formatMsg(locale, 'chat.process.detailsTitle')}
              </Text>
              <Text style={[styles.sheetSubtitle, { color: colors.foregroundSubtle }]}>
                {formatMsg(locale, 'chat.process.detailsSubtitle', { steps: summary.stepCount })}
                {summary.thinkingSec > 0 ? ` · ${summary.thinkingSec}s` : ''}
                {summary.editedFiles > 0
                  ? ` · ${
                      summary.editedFiles === 1
                        ? formatMsg(locale, 'chat.process.editedFile')
                        : formatMsg(locale, 'chat.process.editedFiles', { count: summary.editedFiles })
                    }`
                  : ''}
              </Text>
            </View>
            <Pressable
              onPress={onClose}
              hitSlop={10}
              style={[styles.sheetCloseBtn, { backgroundColor: colors.surface, borderColor: colors.border }]}
            >
              <X size={18} color={colors.foregroundSubtle} />
            </Pressable>
          </View>
          <ScrollView
            style={styles.sheetScroll}
            contentContainerStyle={styles.sheetScrollContent}
            showsVerticalScrollIndicator={false}
          >
            {nodes.map((node) => renderMobileTimelineNode(node, locale, true, onOpenImage))}
          </ScrollView>
        </View>
      </View>
    </Modal>
  );
}

export const TurnItemRow = React.memo(function TurnItemRow({
  item,
  locale,
  expandThinking,
  onOpenImage,
}: {
  item: ChatTurnItem;
  locale: LocaleCode;
  expandThinking: boolean;
  onOpenImage?: (src: string) => void;
}) {
  const colors = useTheme();
  const [traceSheetOpen, setTraceSheetOpen] = useState(false);
  const nodes = useMemo(() => (item.role === 'assistant' ? buildTurnTimeline(item) : []), [item]);
  const partitioned = useMemo(
    () =>
      item.role === 'assistant'
        ? partitionTurnTimeline(nodes, { streaming: Boolean(item.streaming) })
        : null,
    [item.role, nodes, item.streaming],
  );

  if (item.role === 'user') {
    return (
      <View style={styles.userRow}>
        <View style={[styles.userBubble, { backgroundColor: colors.userBubble, borderColor: colors.border }]}>
          {item.images && item.images.length > 0 && (
            <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={styles.thumbRow}>
              {item.images.map((img, idx) => {
                const src =
                  img.image_url || (img.data_b64 ? `data:${img.mime_type || 'image/png'};base64,${img.data_b64}` : '');
                if (!src) return null;
                return (
                  <Pressable key={idx} onPress={() => onOpenImage?.(src)} style={styles.thumbCard}>
                    <Image source={{ uri: src }} style={styles.thumbImg} resizeMode="cover" />
                  </Pressable>
                );
              })}
            </ScrollView>
          )}
          {Boolean(item.text) && (
            <Text selectable style={[styles.userText, { color: colors.foreground }]}>
              {item.text}
            </Text>
          )}
        </View>
      </View>
    );
  }

  if (item.role === 'compaction' || item.role === 'goal' || item.role === 'plugin' || item.role === 'background') {
    const bgLabel =
      item.role === 'background' && item.backgroundNotice
        ? item.backgroundNotice.kind === 'command'
          ? item.backgroundNotice.exitCode && item.backgroundNotice.exitCode !== 0
            ? formatMsg(locale, 'chat.background.commandFailed', { code: item.backgroundNotice.exitCode })
            : formatMsg(locale, 'chat.background.commandCompleted')
          : /fail|error/i.test(item.backgroundNotice.status)
            ? formatMsg(locale, 'chat.background.subagentFailed')
            : formatMsg(locale, 'chat.background.subagentCompleted')
        : '';
    return (
      <View style={[styles.dividerPill, { borderColor: colors.border, backgroundColor: colors.surface }]}>
        <Text style={[styles.dividerText, { color: colors.foregroundSubtle }]} numberOfLines={2}>
          {item.role === 'compaction'
            ? item.compaction?.summary || 'Context compacted'
            : item.role === 'plugin'
              ? item.pluginStatus
                ? `${item.pluginStatus.key}: ${item.pluginStatus.badge}`
                : item.text
              : item.role === 'background'
                ? `${bgLabel}${item.backgroundNotice?.command ? ` · ${item.backgroundNotice.command}` : item.backgroundNotice?.taskId ? ` · ${item.backgroundNotice.taskId}` : ''}`
                : item.goalDivider?.objective || item.goalDivider?.verdict || 'Goal'}
        </Text>
      </View>
    );
  }

  if (nodes.length === 0 && !item.streaming) return null;

  // User explicitly opted into always expanding thinking & process steps
  if (expandThinking || !partitioned || !partitioned.canCollapseProcess) {
    return (
      <View style={styles.assistantTurn} testID="mobile-assistant-turn">
        {nodes.map((node) => renderMobileTimelineNode(node, locale, expandThinking, onOpenImage))}
        {nodes.length === 0 && item.streaming && (
          <View style={styles.disclosureHeader}>
            <ActivityIndicator size="small" color={colors.foregroundSubtle} style={styles.tinySpinner} />
            <Text style={[styles.disclosureLabel, { color: colors.foregroundSubtle }]}>
              {formatMsg(locale, 'chat.working')}
            </Text>
          </View>
        )}
      </View>
    );
  }

  const { processNodes, finalNodes, summary } = partitioned;

  // Live streaming turn on mobile: keep the latest 2 process nodes visible live while folding
  // earlier completed steps into a compact pill so the screen stays focused.
  if (item.streaming) {
    const LIVE_TAIL = 2;
    const earlierNodes = processNodes.length > LIVE_TAIL ? processNodes.slice(0, processNodes.length - LIVE_TAIL) : [];
    const liveTailNodes = processNodes.length > LIVE_TAIL ? processNodes.slice(processNodes.length - LIVE_TAIL) : processNodes;

    return (
      <View style={styles.assistantTurn} testID="mobile-assistant-turn">
        {earlierNodes.length > 0 && (
          <ProcessSummaryPill
            summary={summary}
            locale={locale}
            labelOverride={formatMsg(locale, 'chat.process.previousSteps', { count: earlierNodes.length })}
            onPress={() => setTraceSheetOpen(true)}
          />
        )}
        {liveTailNodes.map((node) => renderMobileTimelineNode(node, locale, false, onOpenImage))}
        {finalNodes.map((node) => renderMobileTimelineNode(node, locale, false, onOpenImage))}
        {nodes.length === 0 && (
          <View style={styles.disclosureHeader}>
            <ActivityIndicator size="small" color={colors.foregroundSubtle} style={styles.tinySpinner} />
            <Text style={[styles.disclosureLabel, { color: colors.foregroundSubtle }]}>
              {formatMsg(locale, 'chat.working')}
            </Text>
          </View>
        )}
        <ProcessDetailSheet
          visible={traceSheetOpen}
          onClose={() => setTraceSheetOpen(false)}
          nodes={processNodes}
          summary={summary}
          locale={locale}
          onOpenImage={onOpenImage}
        />
      </View>
    );
  }

  // Completed turn on mobile: collapse process steps into a single summary pill -> Bottom Sheet,
  // surfacing pinned images and final prose cleanly underneath.
  return (
    <View style={styles.assistantTurn} testID="mobile-assistant-turn">
      <ProcessSummaryPill
        summary={summary}
        locale={locale}
        onPress={() => setTraceSheetOpen(true)}
      />

      {summary.pinnedImages.length > 0 && (
        <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={styles.thumbRow}>
          {summary.pinnedImages.slice(0, 6).map((img, i) => (
            <Pressable
              key={`${img.toolName}_${i}`}
              onPress={() => onOpenImage?.(img.src)}
              style={[styles.thumbCard, { borderColor: colors.border }]}
            >
              <Image source={{ uri: img.src }} style={styles.thumbImg} resizeMode="cover" />
            </Pressable>
          ))}
        </ScrollView>
      )}

      {finalNodes.map((node) => renderMobileTimelineNode(node, locale, false, onOpenImage))}

      <ProcessDetailSheet
        visible={traceSheetOpen}
        onClose={() => setTraceSheetOpen(false)}
        nodes={processNodes}
        summary={summary}
        locale={locale}
        onOpenImage={onOpenImage}
      />
    </View>
  );
});

const styles = StyleSheet.create({
  userRow: {
    alignItems: 'flex-end',
    marginBottom: SPACING.lg,
  },
  userBubble: {
    maxWidth: '86%',
    borderRadius: RADIUS.lg,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 14,
    paddingVertical: 10,
    gap: 8,
  },
  userText: {
    fontSize: 15,
    lineHeight: 22,
  },
  assistantTurn: {
    gap: 10,
    marginBottom: SPACING.xl,
  },
  disclosureWrapper: {
    gap: 4,
  },
  disclosureHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 7,
    minHeight: 28,
  },
  disclosureLabel: {
    fontSize: 13.5,
    fontWeight: '500',
  },
  disclosureTitle: {
    flex: 1,
    fontSize: 13.5,
  },
  previewText: {
    flex: 1,
    fontSize: 12.5,
  },
  monoPreview: {
    flex: 1,
    fontSize: 12,
    fontFamily: MONO_FONT,
  },
  chevronOpen: {
    transform: [{ rotate: '90deg' }],
  },
  tinySpinner: {
    transform: [{ scale: 0.72 }],
  },
  thinkingBody: {
    marginLeft: 6,
    borderLeftWidth: 1.5,
    paddingLeft: SPACING.md,
    paddingVertical: 4,
  },
  thinkingText: {
    fontSize: 13.5,
    lineHeight: 21,
  },
  groupBody: {
    marginLeft: 6,
    borderLeftWidth: 1.5,
    paddingLeft: SPACING.md,
    gap: 6,
    paddingVertical: 2,
  },
  toolWrapper: {
    gap: 6,
  },
  toolDetailBox: {
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    padding: SPACING.md,
    maxHeight: 220,
  },
  monoDetail: {
    fontFamily: MONO_FONT,
    fontSize: 12,
    lineHeight: 18,
  },
  diffBadges: {
    flexDirection: 'row',
    gap: 6,
  },
  diffAdd: {
    fontFamily: MONO_FONT,
    fontSize: 12,
    fontWeight: '600',
  },
  diffDel: {
    fontFamily: MONO_FONT,
    fontSize: 12,
    fontWeight: '600',
  },
  browserCard: {
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: SPACING.md,
    paddingVertical: 8,
    gap: 8,
  },
  browserBody: {
    borderTopWidth: StyleSheet.hairlineWidth,
    paddingTop: 8,
    gap: 6,
  },
  stepBadge: {
    borderRadius: 6,
    paddingHorizontal: 6,
    paddingVertical: 2,
  },
  stepBadgeText: {
    fontSize: 11,
    fontWeight: '600',
  },
  thumbRow: {
    gap: 8,
    paddingVertical: 2,
  },
  thumbCard: {
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    overflow: 'hidden',
  },
  thumbImg: {
    width: 96,
    height: 72,
  },
  dividerPill: {
    alignSelf: 'center',
    borderRadius: RADIUS.pill,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 12,
    paddingVertical: 5,
    marginVertical: SPACING.sm,
  },
  dividerText: {
    fontSize: 12,
  },
  processPill: {
    alignSelf: 'flex-start',
    maxWidth: '100%',
    flexDirection: 'row',
    flexWrap: 'wrap',
    alignItems: 'center',
    columnGap: 6,
    rowGap: 2,
    borderRadius: RADIUS.lg,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 11,
    paddingVertical: 6,
  },
  processPillTitle: {
    fontSize: 13,
    fontWeight: '500',
    flexShrink: 0,
  },
  processPillMeta: {
    fontSize: 12,
    flexShrink: 1,
  },
  sheetOverlay: {
    flex: 1,
    justifyContent: 'flex-end',
  },
  sheetOverlayTablet: {
    justifyContent: 'center',
    alignItems: 'center',
    padding: SPACING.xl,
  },
  sheetBackdrop: {
    position: 'absolute',
    top: 0,
    right: 0,
    bottom: 0,
    left: 0,
    backgroundColor: 'rgba(0,0,0,0.52)',
  },
  sheetCard: {
    borderTopLeftRadius: 20,
    borderTopRightRadius: 20,
    borderWidth: StyleSheet.hairlineWidth,
    maxHeight: '82%',
    minHeight: '42%',
    overflow: 'hidden',
  },
  sheetCardTablet: {
    width: '100%',
    maxWidth: 640,
    maxHeight: '78%',
    borderRadius: 20,
  },
  sheetHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: SPACING.md,
    paddingHorizontal: SPACING.lg,
    paddingVertical: 14,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  sheetTitle: {
    fontSize: 16,
    fontWeight: '600',
  },
  sheetSubtitle: {
    fontSize: 12.5,
    marginTop: 2,
  },
  sheetCloseBtn: {
    width: 32,
    height: 32,
    borderRadius: 16,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  sheetScroll: {
    flex: 1,
  },
  sheetScrollContent: {
    paddingHorizontal: SPACING.lg,
    paddingVertical: SPACING.md,
    gap: 12,
    paddingBottom: 32,
  },
});
