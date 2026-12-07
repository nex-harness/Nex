import React, { useMemo, useState } from 'react';
import {
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import * as Clipboard from 'expo-clipboard';
import * as Haptics from 'expo-haptics';
import { Check, Copy } from 'lucide-react-native';
import { MONO_FONT, RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

type Block =
  | { type: 'code'; lang: string; code: string }
  | { type: 'heading'; level: number; text: string }
  | { type: 'list'; ordered: boolean; items: string[] }
  | { type: 'quote'; text: string }
  | { type: 'hr' }
  | { type: 'paragraph'; text: string };

function parseMarkdownBlocks(input: string): Block[] {
  const lines = input.replace(/\r\n/g, '\n').split('\n');
  const blocks: Block[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) {
      i++;
      continue;
    }

    // Fenced code block
    const fence = line.match(/^```([\w.+-]*)\s*$/);
    if (fence) {
      const lang = fence[1] || '';
      const codeLines: string[] = [];
      i++;
      while (i < lines.length && !/^```\s*$/.test(lines[i])) {
        codeLines.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++;
      blocks.push({ type: 'code', lang, code: codeLines.join('\n') });
      continue;
    }

    // Horizontal rule
    if (/^(-{3,}|\*{3,}|_{3,})\s*$/.test(line.trim())) {
      blocks.push({ type: 'hr' });
      i++;
      continue;
    }

    // Heading
    const heading = line.match(/^(#{1,4})\s+(.+)$/);
    if (heading) {
      blocks.push({ type: 'heading', level: heading[1].length, text: heading[2].trim() });
      i++;
      continue;
    }

    // Blockquote
    if (/^>\s?/.test(line)) {
      const quoteLines: string[] = [];
      while (i < lines.length && /^>\s?/.test(lines[i])) {
        quoteLines.push(lines[i].replace(/^>\s?/, ''));
        i++;
      }
      blocks.push({ type: 'quote', text: quoteLines.join('\n') });
      continue;
    }

    // Unordered list
    if (/^\s*[-*+]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*[-*+]\s+/, ''));
        i++;
      }
      blocks.push({ type: 'list', ordered: false, items });
      continue;
    }

    // Ordered list
    if (/^\s*\d+\.\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*\d+\.\s+/, ''));
        i++;
      }
      blocks.push({ type: 'list', ordered: true, items });
      continue;
    }

    // Paragraph
    const paraLines: string[] = [line];
    i++;
    while (
      i < lines.length &&
      lines[i].trim() &&
      !/^```/.test(lines[i]) &&
      !/^#{1,4}\s+/.test(lines[i]) &&
      !/^>\s?/.test(lines[i]) &&
      !/^\s*[-*+]\s+/.test(lines[i]) &&
      !/^\s*\d+\.\s+/.test(lines[i])
    ) {
      paraLines.push(lines[i]);
      i++;
    }
    blocks.push({ type: 'paragraph', text: paraLines.join('\n') });
  }
  return blocks;
}

function InlineMarkdownText({
  text,
  baseStyle,
}: {
  text: string;
  baseStyle?: object;
}) {
  const colors = useTheme();
  const tokens = useMemo(() => {
    const out: Array<{ kind: 'text' | 'code' | 'bold' | 'italic' | 'link'; value: string }> = [];
    const regex = /(`[^`]+`|\*\*[^*]+\*\*|\*[^*]+\*|\[([^\]]+)\]\(([^)]+)\))/g;
    let lastIndex = 0;
    let match: RegExpExecArray | null;
    while ((match = regex.exec(text)) !== null) {
      if (match.index > lastIndex) {
        out.push({ kind: 'text', value: text.slice(lastIndex, match.index) });
      }
      const raw = match[0];
      if (raw.startsWith('`')) {
        out.push({ kind: 'code', value: raw.slice(1, -1) });
      } else if (raw.startsWith('**')) {
        out.push({ kind: 'bold', value: raw.slice(2, -2) });
      } else if (raw.startsWith('*')) {
        out.push({ kind: 'italic', value: raw.slice(1, -1) });
      } else if (match[2]) {
        out.push({ kind: 'link', value: match[2] });
      }
      lastIndex = regex.lastIndex;
    }
    if (lastIndex < text.length) {
      out.push({ kind: 'text', value: text.slice(lastIndex) });
    }
    return out;
  }, [text]);

  return (
    <Text selectable style={[{ color: colors.foreground, fontSize: 15, lineHeight: 23 }, baseStyle]}>
      {tokens.map((tok, idx) => {
        if (tok.kind === 'code') {
          return (
            <Text
              key={idx}
              style={{
                fontFamily: MONO_FONT,
                fontSize: 13,
                backgroundColor: colors.tag,
                color: colors.foreground,
              }}
            >
              {` ${tok.value} `}
            </Text>
          );
        }
        if (tok.kind === 'bold') {
          return (
            <Text key={idx} style={{ fontWeight: '600' }}>
              {tok.value}
            </Text>
          );
        }
        if (tok.kind === 'italic') {
          return (
            <Text key={idx} style={{ fontStyle: 'italic' }}>
              {tok.value}
            </Text>
          );
        }
        if (tok.kind === 'link') {
          return (
            <Text key={idx} style={{ color: colors.brandBlue, textDecorationLine: 'underline' }}>
              {tok.value}
            </Text>
          );
        }
        return <React.Fragment key={idx}>{tok.value}</React.Fragment>;
      })}
    </Text>
  );
}

function CodeBlockView({ lang, code }: { lang: string; code: string }) {
  const colors = useTheme();
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    await Clipboard.setStringAsync(code);
    void Haptics.selectionAsync().catch(() => {});
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  };

  return (
    <View
      style={[
        styles.codeBox,
        {
          backgroundColor: colors.card,
          borderColor: colors.border,
        },
      ]}
    >
      <View style={[styles.codeHeader, { borderBottomColor: colors.border }]}>
        <Text style={[styles.codeLang, { color: colors.foregroundSubtlest }]}>
          {lang || 'code'}
        </Text>
        <Pressable onPress={() => void handleCopy()} hitSlop={8} style={styles.copyBtn}>
          {copied ? (
            <Check size={14} color={colors.success} />
          ) : (
            <Copy size={14} color={colors.foregroundSubtle} />
          )}
        </Pressable>
      </View>
      <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={styles.codeScroll}>
        <Text selectable style={[styles.codeText, { color: colors.foreground }]}>
          {code}
        </Text>
      </ScrollView>
    </View>
  );
}

export const NativeMarkdown = React.memo(function NativeMarkdown({
  content,
}: {
  content: string;
}) {
  const colors = useTheme();
  const blocks = useMemo(() => parseMarkdownBlocks(content || ''), [content]);

  return (
    <View style={styles.container}>
      {blocks.map((block, idx) => {
        if (block.type === 'code') {
          return <CodeBlockView key={idx} lang={block.lang} code={block.code} />;
        }
        if (block.type === 'hr') {
          return <View key={idx} style={[styles.hr, { backgroundColor: colors.border }]} />;
        }
        if (block.type === 'heading') {
          const fontSize = block.level === 1 ? 20 : block.level === 2 ? 18 : 16;
          return (
            <InlineMarkdownText
              key={idx}
              text={block.text}
              baseStyle={{ fontSize, fontWeight: '700', lineHeight: fontSize + 8, marginTop: 4 }}
            />
          );
        }
        if (block.type === 'quote') {
          return (
            <View key={idx} style={[styles.quote, { borderLeftColor: colors.borderStrong }]}>
              <InlineMarkdownText
                text={block.text}
                baseStyle={{ color: colors.foregroundSubtle }}
              />
            </View>
          );
        }
        if (block.type === 'list') {
          return (
            <View key={idx} style={styles.list}>
              {block.items.map((item, li) => (
                <View key={li} style={styles.listRow}>
                  <Text style={[styles.listBullet, { color: colors.foregroundSubtle }]}>
                    {block.ordered ? `${li + 1}.` : '•'}
                  </Text>
                  <View style={styles.listContent}>
                    <InlineMarkdownText text={item} />
                  </View>
                </View>
              ))}
            </View>
          );
        }
        return <InlineMarkdownText key={idx} text={block.text} />;
      })}
    </View>
  );
});

const styles = StyleSheet.create({
  container: {
    gap: 8,
  },
  codeBox: {
    borderRadius: RADIUS.md,
    borderWidth: StyleSheet.hairlineWidth,
    overflow: 'hidden',
  },
  codeHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: SPACING.md,
    paddingVertical: 6,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  codeLang: {
    fontSize: 11,
    fontFamily: MONO_FONT,
    textTransform: 'lowercase',
  },
  copyBtn: {
    padding: 2,
  },
  codeScroll: {
    padding: SPACING.md,
  },
  codeText: {
    fontFamily: MONO_FONT,
    fontSize: 12.5,
    lineHeight: 19,
  },
  hr: {
    height: StyleSheet.hairlineWidth,
    marginVertical: 4,
  },
  quote: {
    borderLeftWidth: 2,
    paddingLeft: SPACING.md,
    paddingVertical: 2,
  },
  list: {
    gap: 4,
  },
  listRow: {
    flexDirection: 'row',
    alignItems: 'flex-start',
    gap: 8,
  },
  listBullet: {
    fontSize: 15,
    lineHeight: 23,
    minWidth: 16,
  },
  listContent: {
    flex: 1,
  },
});
