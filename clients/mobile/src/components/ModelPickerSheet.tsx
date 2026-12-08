import React, { useMemo } from 'react';
import {
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from 'react-native';
import { Check, Cpu, X } from 'lucide-react-native';
import {
  formatEffortLabel,
  formatMsg,
  resolveEffortLevels,
  type LocaleCode,
  type ModelMeta,
  type ThinkingEffort,
} from '@nex/shared';
import type { MobilePermissionMode } from '@/store/useMobileStore';
import { RADIUS, SPACING } from '@/theme/tokens';
import { useTheme } from '@/theme/ThemeProvider';
import { useResponsiveLayout } from '@/theme/useResponsiveLayout';

const PERMISSION_MODES: Array<{
  value: MobilePermissionMode;
  key:
    | 'mobile.picker.modeInteractive'
    | 'mobile.picker.modePlan'
    | 'mobile.picker.modeFullAccess'
    | 'mobile.picker.modeReadOnly';
}> = [
  { value: 'interactive', key: 'mobile.picker.modeInteractive' },
  { value: 'plan', key: 'mobile.picker.modePlan' },
  { value: 'full_access', key: 'mobile.picker.modeFullAccess' },
  { value: 'read_only', key: 'mobile.picker.modeReadOnly' },
];

/**
 * Pure Model / Thinking Effort / Permission Mode sheet.
 * Runner & Workspace selection is deliberately decoupled into RunnerWorkspaceSheet.
 */
export function ModelPickerSheet({
  visible,
  onClose,
  locale,
  models,
  selectedProviderId,
  selectedModelId,
  thinkingEffort,
  permissionMode,
  onSelectModel,
  onSelectEffort,
  onSelectPermissionMode,
}: {
  visible: boolean;
  onClose: () => void;
  locale: LocaleCode;
  models: ModelMeta[];
  selectedProviderId: string;
  selectedModelId: string;
  thinkingEffort: ThinkingEffort;
  permissionMode: MobilePermissionMode;
  onSelectModel: (providerId: string, modelId: string) => void;
  onSelectEffort: (effort: ThinkingEffort) => void;
  onSelectPermissionMode: (mode: MobilePermissionMode) => void;
}) {
  const colors = useTheme();
  const layout = useResponsiveLayout();
  const selectedModel = useMemo(
    () => models.find((m) => m.provider_id === selectedProviderId && m.id === selectedModelId),
    [models, selectedProviderId, selectedModelId],
  );
  const effortOptions = useMemo(() => resolveEffortLevels(selectedModel), [selectedModel]);

  return (
    <Modal visible={visible} animationType={layout.isTablet ? 'fade' : 'slide'} transparent onRequestClose={onClose}>
      <Pressable style={[styles.backdrop, layout.isTablet && styles.tabletBackdrop]} onPress={onClose}>
        <Pressable
          onPress={() => {}}
          style={[
            styles.sheet,
            layout.isTablet && styles.tabletSheet,
            { backgroundColor: colors.panel, borderColor: colors.border },
          ]}
        >
          <View style={[styles.header, { borderBottomColor: colors.border }]}>
            <Text style={[styles.title, { color: colors.foreground }]}>
              {formatMsg(locale, 'mobile.picker.modelTitle')}
            </Text>
            <Pressable onPress={onClose} hitSlop={8}>
              <X size={20} color={colors.foregroundSubtle} />
            </Pressable>
          </View>

          <ScrollView contentContainerStyle={styles.content}>
            {effortOptions.length > 0 && (
              <>
                <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>
                  {formatMsg(locale, 'mobile.picker.thinkingEffort')}
                </Text>
                <View style={styles.segmentedRow}>
                  {effortOptions.map((opt) => {
                    const active = opt.value === thinkingEffort;
                    return (
                      <Pressable
                        key={opt.value}
                        onPress={() => onSelectEffort(opt.value)}
                        style={[
                          styles.segBtn,
                          {
                            backgroundColor: active ? colors.primary : colors.card,
                            borderColor: active ? colors.primary : colors.border,
                          },
                        ]}
                      >
                        <Text
                          style={[
                            styles.segText,
                            { color: active ? colors.primaryForeground : colors.foreground },
                          ]}
                        >
                          {formatEffortLabel(opt, locale)}
                        </Text>
                      </Pressable>
                    );
                  })}
                </View>
              </>
            )}

            <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>
              {formatMsg(locale, 'mobile.picker.permissionMode')}
            </Text>
            <View style={styles.segmentedRow}>
              {PERMISSION_MODES.map((m) => {
                const active = m.value === permissionMode;
                return (
                  <Pressable
                    key={m.value}
                    onPress={() => onSelectPermissionMode(m.value)}
                    style={[
                      styles.segBtn,
                      {
                        backgroundColor: active ? colors.primary : colors.card,
                        borderColor: active ? colors.primary : colors.border,
                      },
                    ]}
                  >
                    <Text
                      style={[
                        styles.segText,
                        { color: active ? colors.primaryForeground : colors.foreground },
                      ]}
                    >
                      {formatMsg(locale, m.key)}
                    </Text>
                  </Pressable>
                );
              })}
            </View>

            <Text style={[styles.sectionLabel, { color: colors.foregroundSubtlest }]}>
              {formatMsg(locale, 'mobile.picker.models')}
            </Text>
            <View style={styles.list}>
              {models.map((m) => {
                const active = m.provider_id === selectedProviderId && m.id === selectedModelId;
                return (
                  <Pressable
                    key={`${m.provider_id}::${m.id}`}
                    onPress={() => {
                      onSelectModel(m.provider_id, m.id);
                      onClose();
                    }}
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
  tabletBackdrop: {
    justifyContent: 'center',
    alignItems: 'center',
    padding: 24,
  },
  sheet: {
    maxHeight: '80%',
    borderTopLeftRadius: 20,
    borderTopRightRadius: 20,
    borderTopWidth: StyleSheet.hairlineWidth,
  },
  tabletSheet: {
    width: '100%',
    maxWidth: 520,
    maxHeight: '82%',
    borderRadius: 20,
    borderWidth: StyleSheet.hairlineWidth,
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
    textTransform: 'uppercase',
  },
  segmentedRow: {
    flexDirection: 'row',
    gap: 8,
  },
  segBtn: {
    flex: 1,
    height: 36,
    borderRadius: RADIUS.sm,
    borderWidth: StyleSheet.hairlineWidth,
    alignItems: 'center',
    justifyContent: 'center',
    paddingHorizontal: 6,
  },
  segText: {
    fontSize: 12.5,
    fontWeight: '600',
    textTransform: 'capitalize',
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
});
