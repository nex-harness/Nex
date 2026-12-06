import React from 'react';
import {
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import { Check, Cpu, Monitor, X } from 'lucide-react-native';
import type { ModelMeta, RunnerRecord, ThinkingEffort } from '@nex/shared';
import { RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';

const EFFORTS: ThinkingEffort[] = ['low', 'medium', 'high'];

export function ModelRunnerSheet({
  visible,
  onClose,
  runners,
  models,
  selectedRunnerId,
  selectedProviderId,
  selectedModelId,
  thinkingEffort,
  onSelectRunner,
  onSelectModel,
  onSelectEffort,
}: {
  visible: boolean;
  onClose: () => void;
  runners: RunnerRecord[];
  models: ModelMeta[];
  selectedRunnerId: string;
  selectedProviderId: string;
  selectedModelId: string;
  thinkingEffort: ThinkingEffort;
  onSelectRunner: (runnerId: string) => void;
  onSelectModel: (providerId: string, modelId: string) => void;
  onSelectEffort: (effort: ThinkingEffort) => void;
}) {
  const colors = useTheme();

  return (
    <Modal visible={visible} animationType="slide" transparent onRequestClose={onClose}>
      <Pressable style={styles.backdrop} onPress={onClose}>
        <Pressable
          onPress={() => {}}
          style={[styles.sheet, { backgroundColor: colors.panel, borderTopColor: colors.border }]}
        >
          <View style={[styles.header, { borderBottomColor: colors.border }]}>
            <Text style={[styles.title, { color: colors.foreground }]}>Runner & Model</Text>
            <Pressable onPress={onClose} hitSlop={8}>
              <X size={20} color={colors.foregroundSubtle} />
            </Pressable>
          </View>

          <ScrollView contentContainerStyle={styles.content}>
            <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>RUNNERS</Text>
            <View style={styles.list}>
              {runners.map((r) => {
                const active = r.id === selectedRunnerId;
                return (
                  <Pressable
                    key={r.id}
                    onPress={() => onSelectRunner(r.id)}
                    style={[
                      styles.row,
                      {
                        backgroundColor: active ? colors.cardSelected : colors.card,
                        borderColor: active ? colors.brandBlue : colors.border,
                      },
                    ]}
                  >
                    <Monitor size={15} color={r.status === 'online' ? colors.success : colors.foregroundSubtlest} />
                    <View style={styles.rowBody}>
                      <Text style={[styles.rowTitle, { color: colors.foreground }]}>{r.name || r.id}</Text>
                      <Text style={[styles.rowSub, { color: colors.foregroundSubtlest }]}>
                        {r.os}/{r.arch} · {r.status}
                      </Text>
                    </View>
                    {active && <Check size={16} color={colors.brandBlue} />}
                  </Pressable>
                );
              })}
            </View>

            <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>THINKING EFFORT</Text>
            <View style={styles.effortRow}>
              {EFFORTS.map((eff) => {
                const active = eff === thinkingEffort;
                return (
                  <Pressable
                    key={eff}
                    onPress={() => onSelectEffort(eff)}
                    style={[
                      styles.effortBtn,
                      {
                        backgroundColor: active ? colors.primary : colors.card,
                        borderColor: active ? colors.primary : colors.border,
                      },
                    ]}
                  >
                    <Text
                      style={[
                        styles.effortText,
                        { color: active ? colors.primaryForeground : colors.foreground },
                      ]}
                    >
                      {eff}
                    </Text>
                  </Pressable>
                );
              })}
            </View>

            <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>MODELS</Text>
            <View style={styles.list}>
              {models.map((m) => {
                const active = m.provider_id === selectedProviderId && m.id === selectedModelId;
                return (
                  <Pressable
                    key={`${m.provider_id}::${m.id}`}
                    onPress={() => onSelectModel(m.provider_id, m.id)}
                    style={[
                      styles.row,
                      {
                        backgroundColor: active ? colors.cardSelected : colors.card,
                        borderColor: active ? colors.brandBlue : colors.border,
                      },
                    ]}
                  >
                    <Cpu size={15} color={colors.foregroundSubtle} />
                    <View style={styles.rowBody}>
                      <Text numberOfLines={1} style={[styles.rowTitle, { color: colors.foreground }]}>
                        {m.display_name || m.id}
                      </Text>
                      <Text numberOfLines={1} style={[styles.rowSub, { color: colors.foregroundSubtlest }]}>
                        {m.provider_id}
                      </Text>
                    </View>
                    {active && <Check size={16} color={colors.brandBlue} />}
                  </Pressable>
                );
              })}
            </View>
          </ScrollView>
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
  sheet: {
    maxHeight: '78%',
    borderTopLeftRadius: 20,
    borderTopRightRadius: 20,
    borderTopWidth: StyleSheet.hairlineWidth,
  },
  header: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: SPACING.lg,
    paddingVertical: 14,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  title: {
    fontSize: 16,
    fontWeight: '600',
  },
  content: {
    padding: SPACING.lg,
    gap: 12,
    paddingBottom: 32,
  },
  sectionLabel: {
    fontSize: 11,
    fontWeight: '600',
    letterSpacing: 0.6,
    marginTop: 4,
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
  effortRow: {
    flexDirection: 'row',
    gap: 8,
  },
  effortBtn: {
    flex: 1,
    height: 36,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
  },
  effortText: {
    fontSize: 13,
    fontWeight: '600',
    textTransform: 'capitalize',
  },
});
