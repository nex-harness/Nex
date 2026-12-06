import React, { useMemo, useState } from 'react';
import {
  ActivityIndicator,
  Image,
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
} from 'lucide-react-native';
import {
  buildTurnTimeline,
  formatMsg,
  type ChatTurnItem,
  type LocaleCode,
  type ToolCallCard,
  type TurnTimelineNode,
} from '@nex/shared';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';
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
  if (tc.name === 'bash') {
    const cmd = typeof a.command === 'string' ? a.command.trim().split('\n')[0] : '';
    return { label: tc.status === 'running' ? 'Running' : 'Ran', detail: cmd };
  }
  if (tc.name === 'read') {
    return { label: 'Read', detail: shortPath(String(a.file_path || a.path || '')) };
  }
  if (tc.name === 'edit' || tc.name === 'write') {
    return {
      label: tc.name === 'edit' ? 'Edited' : 'Wrote',
      detail: shortPath(String(a.file_path || a.path || '')),
    };
  }
  if (tc.name === 'grep' || tc.name === 'glob') {
    return { label: 'Search', detail: String(a.pattern || a.query || '') };
  }
  if (tc.name === 'browser') {
    const act = String(a.action || '');
    const target = String(a.url || a.selector || a.ref || '');
    return { label: `Browser ${act}`.trim(), detail: target };
  }
  return { label: tc.name, detail: '' };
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

  const Icon =
    tc.name === 'bash'
      ? Terminal
      : tc.name === 'read' || tc.name === 'edit' || tc.name === 'write'
        ? FileCode2
        : tc.name === 'grep' || tc.name === 'glob'
          ? Search
          : tc.name === 'browser'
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
        {(tc.additions || tc.deletions) ? (
          <View style={styles.diffBadges}>
            {Boolean(tc.additions) && (
              <Text style={[styles.diffAdd, { color: colors.diffAddedFg }]}>+{tc.additions}</Text>
            )}
            {Boolean(tc.deletions) && (
              <Text style={[styles.diffDel, { color: colors.diffRemovedFg }]}>-{tc.deletions}</Text>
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
          {tc.diff ? (
            <ScrollView horizontal showsHorizontalScrollIndicator={false}>
              <Text selectable style={[styles.monoDetail, { color: colors.foreground }]}>
                {tc.diff}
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

  if (tools.length === 1) {
    return <ToolRow tc={tools[0]} onOpenImage={onOpenImage} />;
  }

  const running = tools.some((tc) => tc.status === 'running');
  const summary = useMemo(() => {
    let reads = 0;
    let searches = 0;
    let other = 0;
    for (const tc of tools) {
      if (tc.name === 'read') reads++;
      else if (tc.name === 'grep' || tc.name === 'glob' || tc.name === 'websearch') searches++;
      else other++;
    }
    const parts: string[] = [];
    if (reads > 0) parts.push(formatMsg(locale, 'chat.explore.reads', { count: reads }));
    if (searches > 0) parts.push(formatMsg(locale, 'chat.explore.searches', { count: searches }));
    if (other > 0) parts.push(formatMsg(locale, 'chat.explore.other', { count: other }));
    return parts.join(', ');
  }, [tools, locale]);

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

  if (tools.length === 1) {
    return <ToolRow tc={tools[0]} onOpenImage={onOpenImage} />;
  }

  const running = tools.some((tc) => tc.status === 'running');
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
  const nodes = useMemo(() => (item.role === 'assistant' ? buildTurnTimeline(item) : []), [item]);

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

  if (item.role === 'compaction' || item.role === 'goal') {
    return (
      <View style={[styles.dividerPill, { borderColor: colors.border, backgroundColor: colors.surface }]}>
        <Text style={[styles.dividerText, { color: colors.foregroundSubtle }]}>
          {item.role === 'compaction'
            ? item.compaction?.summary || 'Context compacted'
            : item.goalDivider?.objective || item.goalDivider?.verdict || 'Goal'}
        </Text>
      </View>
    );
  }

  if (nodes.length === 0 && !item.streaming) return null;

  return (
    <View style={styles.assistantTurn} testID="mobile-assistant-turn">
      {nodes.map((node) => {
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
      })}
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
});
