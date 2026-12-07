import React, { useEffect, useMemo, useState } from 'react';
import {
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from 'react-native';
import * as Haptics from 'expo-haptics';
import { Check, HelpCircle } from 'lucide-react-native';
import {
  formatMsg,
  type LocaleCode,
  type PendingUIPrompt,
  type UIPromptOption,
} from '@nex/shared';
import { RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

function normalizeOption(opt: string | UIPromptOption): { label: string; description?: string } {
  return typeof opt === 'string' ? { label: opt } : opt;
}

export function UIPromptCard({
  prompt,
  locale,
  onResolve,
}: {
  prompt: PendingUIPrompt;
  locale: LocaleCode;
  onResolve: (requestId: string, confirmed: boolean, value: string, canceled?: boolean) => void;
}) {
  const colors = useTheme();
  const questions = useMemo(() => {
    if (prompt.questions && prompt.questions.length > 0) return prompt.questions;
    const opts =
      prompt.optionItems && prompt.optionItems.length > 0
        ? prompt.optionItems
        : (prompt.options || []).map((label) => ({ label }));
    return [
      {
        id: 'q0',
        kind: prompt.kind,
        header: prompt.header,
        question: prompt.title,
        message: prompt.message,
        options: opts,
        placeholder: prompt.placeholder,
        defaultValue: prompt.defaultValue,
        allowCustom: prompt.allowCustom,
        multiSelect: prompt.multiSelect,
      },
    ];
  }, [prompt]);

  const [step, setStep] = useState(0);
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const [multiSelected, setMultiSelected] = useState<Record<string, string[]>>({});
  const [customText, setCustomText] = useState('');

  useEffect(() => {
    setStep(0);
    setAnswers({});
    setMultiSelected({});
    setCustomText(prompt.defaultValue || '');
  }, [prompt.requestId, prompt.defaultValue]);

  const cur = questions[step] || questions[0];
  const curId = cur.id || `q${step}`;
  const isMultiStep = questions.length > 1;
  const isLastStep = step >= questions.length - 1;
  const options = (cur.options || []).map(normalizeOption);
  const isConfirm = cur.kind === 'confirm';
  const isSelect = cur.kind === 'select' && options.length > 0;

  const commitValue = (val: string, confirmed = true) => {
    void Haptics.selectionAsync().catch(() => {});
    if (!isMultiStep) {
      onResolve(prompt.requestId, confirmed, val, false);
      return;
    }
    const nextAnswers = { ...answers, [curId]: val };
    setAnswers(nextAnswers);
    if (isLastStep) {
      onResolve(prompt.requestId, true, JSON.stringify(nextAnswers), false);
    } else {
      setStep((s) => s + 1);
      setCustomText('');
    }
  };

  const toggleMultiOption = (label: string) => {
    setMultiSelected((prev) => {
      const list = prev[curId] || [];
      const next = list.includes(label) ? list.filter((x) => x !== label) : [...list, label];
      return { ...prev, [curId]: next };
    });
  };

  const handleSubmitCurrent = () => {
    if (cur.multiSelect) {
      const chosen = multiSelected[curId] || [];
      const combined = customText.trim() ? [...chosen, customText.trim()] : chosen;
      commitValue(combined.join(', '));
      return;
    }
    if (customText.trim()) {
      commitValue(customText.trim());
    }
  };

  return (
    <View style={[styles.card, { backgroundColor: colors.card, borderColor: colors.brandBlue }]}>
      <View style={styles.head}>
        <HelpCircle size={16} color={colors.brandBlue} />
        <Text style={[styles.title, { color: colors.foreground }]}>
          {cur.question}
        </Text>
        {isMultiStep && (
          <Text style={[styles.progress, { color: colors.foregroundSubtlest }]}>
            {formatMsg(locale, 'mobile.chat.questionProgress', {
              current: step + 1,
              total: questions.length,
            })}
          </Text>
        )}
      </View>

      {Boolean(cur.message) && (
        <Text style={[styles.message, { color: colors.foregroundSubtle }]}>{cur.message}</Text>
      )}

      {isConfirm ? (
        <View style={styles.actionRow}>
          <Pressable
            onPress={() => commitValue('no', false)}
            style={[styles.btn, { backgroundColor: colors.surface, borderColor: colors.borderStrong }]}
          >
            <Text style={[styles.btnText, { color: colors.foreground }]}>
              {formatMsg(locale, 'mobile.chat.deny')}
            </Text>
          </Pressable>
          <Pressable
            onPress={() => commitValue('yes', true)}
            style={[styles.btn, { backgroundColor: colors.primary, borderColor: colors.primary }]}
          >
            <Text style={[styles.btnText, { color: colors.primaryForeground }]}>
              {formatMsg(locale, 'mobile.chat.approve')}
            </Text>
          </Pressable>
        </View>
      ) : (
        <>
          {isSelect && (
            <ScrollView style={styles.optionsScroll} contentContainerStyle={styles.optionsList}>
              {options.map((opt) => {
                const picked = (multiSelected[curId] || []).includes(opt.label);
                return (
                  <Pressable
                    key={opt.label}
                    onPress={() => {
                      if (cur.multiSelect) {
                        toggleMultiOption(opt.label);
                      } else {
                        commitValue(opt.label);
                      }
                    }}
                    style={[
                      styles.optBtn,
                      {
                        backgroundColor: picked ? colors.cardSelected : colors.surface,
                        borderColor: picked ? colors.brandBlue : colors.border,
                      },
                    ]}
                  >
                    <View style={styles.optBody}>
                      <Text style={[styles.optLabel, { color: colors.foreground }]}>{opt.label}</Text>
                      {Boolean(opt.description) && (
                        <Text style={[styles.optDesc, { color: colors.foregroundSubtlest }]}>
                          {opt.description}
                        </Text>
                      )}
                    </View>
                    {picked && <Check size={15} color={colors.brandBlue} />}
                  </Pressable>
                );
              })}
            </ScrollView>
          )}

          {(!isSelect || cur.allowCustom !== false) && (
            <View style={styles.inputRow}>
              <TextInput
                value={customText}
                onChangeText={setCustomText}
                placeholder={cur.placeholder || formatMsg(locale, 'mobile.chat.customAnswerPlaceholder')}
                placeholderTextColor={colors.foregroundSubtlest}
                style={[
                  styles.input,
                  { backgroundColor: colors.input, borderColor: colors.borderStrong, color: colors.foreground },
                ]}
              />
              <Pressable
                onPress={handleSubmitCurrent}
                disabled={!customText.trim() && !(multiSelected[curId]?.length)}
                style={[
                  styles.submitBtn,
                  {
                    backgroundColor:
                      customText.trim() || multiSelected[curId]?.length ? colors.primary : colors.tag,
                  },
                ]}
              >
                <Text
                  style={{
                    color:
                      customText.trim() || multiSelected[curId]?.length
                        ? colors.primaryForeground
                        : colors.foregroundSubtlest,
                    fontSize: 13,
                    fontWeight: '600',
                  }}
                >
                  {formatMsg(locale, isLastStep ? 'mobile.chat.submit' : 'mobile.chat.next')}
                </Text>
              </Pressable>
            </View>
          )}
        </>
      )}

      <Pressable
        onPress={() => onResolve(prompt.requestId, false, '', true)}
        style={styles.skipBtn}
      >
        <Text style={[styles.skipText, { color: colors.foregroundSubtlest }]}>
          {formatMsg(locale, 'mobile.chat.skip')}
        </Text>
      </Pressable>
    </View>
  );
}

const styles = StyleSheet.create({
  card: {
    marginHorizontal: SPACING.md,
    marginBottom: SPACING.sm,
    borderRadius: RADIUS.md,
    borderWidth: 1,
    padding: SPACING.md,
    gap: 8,
  },
  head: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
  },
  title: {
    flex: 1,
    fontSize: 14,
    fontWeight: '600',
  },
  progress: {
    fontSize: 11.5,
  },
  message: {
    fontSize: 13,
    lineHeight: 18,
  },
  optionsScroll: {
    maxHeight: 180,
  },
  optionsList: {
    gap: 6,
  },
  optBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    paddingHorizontal: 10,
    paddingVertical: 8,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
  },
  optBody: {
    flex: 1,
    minWidth: 0,
  },
  optLabel: {
    fontSize: 13.5,
    fontWeight: '500',
  },
  optDesc: {
    fontSize: 12,
    marginTop: 1,
  },
  inputRow: {
    flexDirection: 'row',
    gap: 8,
  },
  input: {
    flex: 1,
    height: 36,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 10,
    fontSize: 13.5,
  },
  submitBtn: {
    height: 36,
    paddingHorizontal: 12,
    borderRadius: RADIUS.sm,
    alignItems: 'center',
    justifyContent: 'center',
  },
  actionRow: {
    flexDirection: 'row',
    gap: 10,
  },
  btn: {
    flex: 1,
    height: 36,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  btnText: {
    fontSize: 14,
    fontWeight: '600',
  },
  skipBtn: {
    alignSelf: 'flex-end',
    paddingVertical: 2,
  },
  skipText: {
    fontSize: 12,
  },
});
