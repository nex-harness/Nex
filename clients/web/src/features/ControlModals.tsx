import {
  Check,
  ChevronLeft,
  ChevronRight,
  Copy,
  FileText,
  FolderCheck,
  Info,
  ListTodo,
  Maximize2,
  Minimize2,
  ShieldAlert,
  ShieldCheck,
  Terminal,
  TriangleAlert,
  X,
} from 'lucide-react';
import { type KeyboardEvent as ReactKeyboardEvent, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNexStore } from '../core/store';
import { PendingApproval, PendingUIPrompt, UIPromptOption } from '../core/types';
import { formatMsg, type LocaleCode } from '../i18n/messages';
import { MarkdownRenderer } from './MarkdownRenderer';

function approvalScopeCopy(
  locale: LocaleCode,
  kind?: PendingApproval['approvalScopeKind'],
  label?: string,
): { button: string; hint: string } | null {
  if (!kind || !label) return null;
  switch (kind) {
    case 'command_prefix':
      return {
        button: formatMsg(locale, 'chat.permission.allowCommandPrefix', { scope: label }),
        hint: formatMsg(locale, 'chat.permission.commandPrefixScope', { scope: label }),
      };
    case 'workspace_edits':
      return {
        button: formatMsg(locale, 'chat.permission.allowWorkspaceEdits'),
        hint: formatMsg(locale, 'chat.permission.workspaceEditsScope', { dir: label }),
      };
    case 'acp_always':
      return {
        button: formatMsg(locale, 'chat.permission.allowAcpAlways', { scope: label }),
        hint: formatMsg(locale, 'chat.permission.acpAlwaysScope', { scope: label }),
      };
    case 'tool':
      return {
        button: formatMsg(locale, 'chat.permission.allowTool', { scope: label }),
        hint: formatMsg(locale, 'chat.permission.toolScope', { scope: label }),
      };
    default:
      return null;
  }
}

function parseBashApprovalPreview(toolName: string, argsJson: string): { command: string; cwd?: string; description?: string } | null {
  if (toolName !== 'bash') return null;
  try {
    const parsed = JSON.parse(argsJson || '{}') as Record<string, unknown>;
    if (typeof parsed.command === 'string' && parsed.command.trim()) {
      return {
        command: parsed.command,
        cwd: typeof parsed.cwd === 'string' && parsed.cwd.trim() ? parsed.cwd.trim() : undefined,
        description:
          typeof parsed.description === 'string' && parsed.description.trim()
            ? parsed.description.trim()
            : undefined,
      };
    }
  } catch {
    // fall back to raw JSON
  }
  return null;
}

export function ApprovalModal({ approval }: { approval: PendingApproval }) {
  const locale = useNexStore((s) => s.locale);
  const resolveApproval = useNexStore((s) => s.resolveApproval);

  const argsPreview = approval.argsJson || '{}';
  const bashPreview = useMemo(
    () => parseBashApprovalPreview(approval.toolName, argsPreview),
    [approval.toolName, argsPreview],
  );
  const approvalDirectory = approval.approvalDirectory || '';
  const scopeCopy = useMemo(
    () => approvalScopeCopy(locale, approval.approvalScopeKind, approval.approvalScopeLabel),
    [locale, approval.approvalScopeKind, approval.approvalScopeLabel],
  );
  const approvalWarning = approval.approvalWarning || '';
  // The Runner only offers the in-flight full-access switch when it can honour it; ACP and
  // legacy runners omit the flag entirely, so the button stays hidden by default.
  const canSwitchToFullAccess = approval.canSwitchToFullAccess === true;
  const secondaryGrantCount = (approvalDirectory ? 1 : 0) + (scopeCopy ? 1 : 0);

  return (
    <div className="nex-dialog-overlay fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-[1px]">
      <div className="nex-dialog-content max-h-full w-full max-w-lg overflow-y-auto rounded-2xl border border-border bg-popover p-5 text-foreground shadow-lg">
        <div className="flex items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            <span className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-warning-surface text-warning-surface-fg">
              <ShieldAlert className="size-4" />
            </span>
            <h3 className="truncate text-ui-base font-semibold text-foreground">
              {formatMsg(locale, 'chat.permission.title')}
            </h3>
            <span className="shrink-0 rounded-md border border-warning/30 bg-warning-surface px-1.5 py-0.5 text-ui-xs font-medium text-warning-surface-fg">
              {formatMsg(locale, 'chat.permission.awaiting')}
            </span>
            {(approval.targetRunnerId || approval.childSessionId) && (
              <span
                data-testid="approval-remote-runner-badge"
                className="shrink-0 rounded-md border border-brand-blue/30 bg-brand-blue/10 px-1.5 py-0.5 text-ui-xs font-medium text-brand-blue"
              >
                {formatMsg(locale, 'modal.remoteRunnerBadge', {
                  runner: approval.targetRunnerName || approval.targetRunnerId || approval.runnerId,
                })}
              </span>
            )}
          </div>
          <span className="shrink-0 font-mono text-ui-xs text-foreground-subtlest">
            {approval.targetRunnerId || approval.runnerId}
          </span>
        </div>

        <div className="mt-3 flex items-start gap-2 rounded-xl border border-border bg-surface px-3 py-2.5">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" />
          <div className="min-w-0 text-ui-sm text-foreground-subtle">
            <span>{formatMsg(locale, 'modal.theAgentWantsToRun')}</span>
            <code className="rounded bg-tag px-1.5 py-0.5 font-mono text-ui-xs text-foreground">{approval.toolName}</code>
            <span>{formatMsg(locale, 'modal.reviewTheArgumentsBeforeAllowing')}</span>
          </div>
        </div>

        {approvalWarning && (
          <div
            data-testid="approval-warning"
            className="mt-3 flex items-start gap-2 rounded-xl border border-destructive/40 bg-destructive-surface px-3 py-2.5 text-ui-sm text-destructive-surface-fg"
          >
            <ShieldAlert className="mt-0.5 size-4 shrink-0" />
            <span className="min-w-0 break-words">
              {formatMsg(locale, 'chat.permission.highRiskWarning', { reason: approvalWarning })}
            </span>
          </div>
        )}

        {bashPreview ? (
          <div className="mt-3 space-y-1.5 rounded-xl border border-border bg-surface p-3">
            {bashPreview.description && (
              <div className="text-ui-xs text-foreground-subtlest">{bashPreview.description}</div>
            )}
            <pre className="max-h-56 overflow-auto font-mono text-ui-sm whitespace-pre-wrap text-foreground">
              {bashPreview.command}
            </pre>
            {bashPreview.cwd && (
              <div className="font-mono text-ui-xs text-foreground-subtlest">
                {formatMsg(locale, 'chat.permission.workingDirectory', { cwd: bashPreview.cwd })}
              </div>
            )}
          </div>
        ) : (
          <pre className="mt-3 max-h-56 overflow-auto rounded-xl border border-border bg-surface p-3 font-mono text-ui-sm whitespace-pre-wrap text-foreground-subtle">
            {argsPreview}
          </pre>
        )}

        {approvalDirectory && (
          <div
            data-testid="approval-directory-scope"
            className="mt-3 break-words whitespace-pre-wrap rounded-xl border border-border bg-surface px-3 py-2.5 text-ui-sm text-foreground-subtle"
          >
            {formatMsg(locale, 'chat.permission.directoryScope', { dir: approvalDirectory })}
          </div>
        )}

        {scopeCopy && (
          <div
            data-testid="approval-scope-hint"
            className="mt-2 break-words whitespace-pre-wrap rounded-xl border border-border bg-surface px-3 py-2.5 text-ui-sm text-foreground-subtle"
          >
            {scopeCopy.hint}
          </div>
        )}

        <div className="mt-4 grid grid-cols-1 gap-2 sm:grid-cols-2">
          <button
            type="button"
            data-testid="approval-deny-btn"
            onClick={() => resolveApproval(approval.approvalId, false)}
            className="flex min-h-9 items-center justify-center gap-1.5 rounded-lg border border-border px-3.5 text-ui-sm text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground"
          >
            <X className="size-3.5" />
            <span>{formatMsg(locale, 'chat.permission.deny')}</span>
          </button>
          <button
            type="button"
            data-testid="approval-approve-once-btn"
            onClick={() => resolveApproval(approval.approvalId, true)}
            className="flex min-h-9 items-center justify-center gap-1.5 rounded-lg bg-primary px-4 text-ui-sm font-medium text-primary-foreground transition-opacity hover:opacity-90"
          >
            <span>{formatMsg(locale, 'chat.permission.allowOnce')}</span>
          </button>
          {approvalDirectory && (
            <button
              type="button"
              data-testid="approval-directory-btn"
              onClick={() => resolveApproval(approval.approvalId, true, { approveDirectory: true })}
              className="flex min-h-9 items-center justify-center gap-1.5 rounded-lg border border-border bg-surface px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-surface-hover"
            >
              <FolderCheck className="size-3.5 text-success" />
              <span>{formatMsg(locale, 'chat.permission.allowDirectory')}</span>
            </button>
          )}
          {scopeCopy && (
            <button
              type="button"
              data-testid="approval-scope-btn"
              onClick={() => resolveApproval(approval.approvalId, true, { approveScope: true })}
              className={`flex min-h-9 items-center justify-center gap-1.5 rounded-lg border border-border bg-surface px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-surface-hover ${secondaryGrantCount === 1 && !canSwitchToFullAccess ? 'sm:col-span-2' : ''}`}
            >
              {approval.approvalScopeKind === 'command_prefix' ? (
                <Terminal className="size-3.5 shrink-0 text-success" />
              ) : (
                <FolderCheck className="size-3.5 shrink-0 text-success" />
              )}
              <span className="truncate">{scopeCopy.button}</span>
            </button>
          )}
          {canSwitchToFullAccess && (
            <button
              type="button"
              data-testid="approval-full-access-btn"
              onClick={() => resolveApproval(approval.approvalId, true, { switchToFullAccess: true })}
              className={`flex min-h-9 items-center justify-center gap-1.5 rounded-lg border border-border bg-surface px-3 text-ui-sm font-medium text-foreground transition-colors hover:bg-surface-hover ${secondaryGrantCount === 1 ? '' : 'sm:col-span-2'}`}
            >
              <ShieldCheck className="size-3.5 text-success" />
              <span>{formatMsg(locale, 'modal.allowAndSwitchToFull')}</span>
            </button>
          )}
        </div>
      </div>
    </div>
  );
}

interface NormalizedQuestion {
  header?: string;
  question: string;
  message?: string;
  kind: 'select' | 'confirm' | 'input';
  options: UIPromptOption[];
  multiSelect: boolean;
  allowCustom: boolean;
  placeholder?: string;
  defaultValue?: string;
}

interface QuestionAnswerDraft {
  selectedIndices: number[];
  customText: string;
  useCustom: boolean;
}

function splitLegacyOption(raw: string): UIPromptOption {
  const trimmed = raw.trim();
  const emIdx = trimmed.indexOf(' — ');
  if (emIdx > 0) {
    return {
      label: trimmed.slice(0, emIdx).trim(),
      description: trimmed.slice(emIdx + 3).trim() || undefined,
    };
  }
  return { label: trimmed };
}

function normalizePromptQuestions(prompt: PendingUIPrompt, locale: LocaleCode): NormalizedQuestion[] {
  const toQuestion = (input: {
    header?: string;
    question: string;
    message?: string;
    kind?: 'select' | 'confirm' | 'input';
    options?: UIPromptOption[];
    legacyOptions?: string[];
    multiSelect?: boolean;
    allowCustom?: boolean;
    placeholder?: string;
    defaultValue?: string;
  }): NormalizedQuestion => {
    let options: UIPromptOption[] = [];
    if (input.options && input.options.length > 0) {
      options = input.options;
    } else if (input.legacyOptions && input.legacyOptions.length > 0) {
      options = input.legacyOptions.map(splitLegacyOption).filter((o) => o.label.length > 0);
    }

    const kind = input.kind || (options.length > 0 ? 'select' : 'input');
    if (kind === 'confirm' && options.length === 0) {
      options = [
        { label: formatMsg(locale, 'questionCard.yes') },
        { label: formatMsg(locale, 'questionCard.no') },
      ];
    }

    const allowCustom =
      kind === 'input'
        ? true
        : kind === 'confirm'
          ? input.allowCustom === true
          : input.allowCustom !== false;

    return {
      header: input.header?.trim() || undefined,
      question: input.question,
      message: input.message?.trim() || undefined,
      kind,
      options,
      multiSelect: Boolean(input.multiSelect),
      allowCustom,
      placeholder: input.placeholder?.trim() || undefined,
      defaultValue: input.defaultValue,
    };
  };

  if (prompt.questions && prompt.questions.length > 0) {
    return prompt.questions.map((q, idx) =>
      toQuestion({
        header: q.header || (idx === 0 ? prompt.header : undefined),
        question: q.question || prompt.title,
        message: q.message,
        kind: q.kind,
        options: q.options,
        multiSelect: q.multiSelect,
        allowCustom: q.allowCustom,
        placeholder: q.placeholder,
        defaultValue: q.defaultValue,
      }),
    );
  }

  return [
    toQuestion({
      header: prompt.header,
      question: prompt.title,
      message: prompt.message,
      kind: prompt.kind,
      options: prompt.optionItems,
      legacyOptions: prompt.options,
      multiSelect: prompt.multiSelect,
      allowCustom: prompt.allowCustom,
      placeholder: prompt.placeholder,
      defaultValue: prompt.defaultValue,
    }),
  ];
}

function initialDraftForQuestion(q: NormalizedQuestion): QuestionAnswerDraft {
  const def = (q.defaultValue || '').trim();
  if (def) {
    const matchIdx = q.options.findIndex((o) => o.label === def);
    if (matchIdx >= 0) {
      return { selectedIndices: [matchIdx], customText: '', useCustom: false };
    }
    if (q.kind === 'confirm') {
      const lower = def.toLowerCase();
      if (lower === 'yes' || lower === 'true' || lower === 'y') {
        return { selectedIndices: [0], customText: '', useCustom: false };
      }
      if (lower === 'no' || lower === 'false' || lower === 'n') {
        return { selectedIndices: [1], customText: '', useCustom: false };
      }
    }
    return { selectedIndices: [], customText: q.defaultValue || '', useCustom: true };
  }
  return { selectedIndices: [], customText: '', useCustom: false };
}

function resolveQuestionAnswer(q: NormalizedQuestion, draft: QuestionAnswerDraft): string {
  const chosen: string[] = [];
  for (const idx of draft.selectedIndices) {
    const opt = q.options[idx];
    if (opt) chosen.push(opt.label);
  }
  const custom = draft.customText.trim();
  if (custom && (draft.useCustom || q.multiSelect || chosen.length === 0)) {
    chosen.push(custom);
  }
  return chosen.join(', ');
}

export function InlineQuestionCard({ prompt }: { prompt: PendingUIPrompt }) {
  const locale = useNexStore((s) => s.locale);
  const resolveUIPrompt = useNexStore((s) => s.resolveUIPrompt);

  const questions = useMemo(() => normalizePromptQuestions(prompt, locale), [prompt, locale]);
  const [pageIdx, setPageIdx] = useState(0);
  const [drafts, setDrafts] = useState<QuestionAnswerDraft[]>(() => questions.map(initialDraftForQuestion));
  const [focusedRow, setFocusedRow] = useState<number>(0);

  const cardRef = useRef<HTMLDivElement | null>(null);
  const customInputRef = useRef<HTMLInputElement | null>(null);
  const rowBtnRefs = useRef<Array<HTMLButtonElement | null>>([]);

  useEffect(() => {
    setPageIdx(0);
    setDrafts(questions.map(initialDraftForQuestion));
    setFocusedRow(0);
  }, [prompt.requestId, questions]);

  const currentQ = questions[pageIdx] || questions[0];
  const currentDraft = drafts[pageIdx] || { selectedIndices: [], customText: '', useCustom: false };
  const rowCount = currentQ.options.length + (currentQ.allowCustom ? 1 : 0);
  const customRowIdx = currentQ.allowCustom ? currentQ.options.length : -1;

  useEffect(() => {
    if (currentQ.options.length === 0 && currentQ.allowCustom) {
      setFocusedRow(0);
      customInputRef.current?.focus();
    } else {
      setFocusedRow(0);
      cardRef.current?.focus();
    }
  }, [prompt.requestId, pageIdx, currentQ.options.length, currentQ.allowCustom]);

  const allAnswered = questions.every((q, idx) => resolveQuestionAnswer(q, drafts[idx] || { selectedIndices: [], customText: '', useCustom: false }).length > 0);

  const updateDraft = (idx: number, updater: (prev: QuestionAnswerDraft) => QuestionAnswerDraft) => {
    setDrafts((prev) => {
      const next = prev.slice();
      const base = next[idx] || { selectedIndices: [], customText: '', useCustom: false };
      next[idx] = updater(base);
      return next;
    });
  };

  const submitDrafts = (draftsToSubmit: QuestionAnswerDraft[]) => {
    const ready = questions.every(
      (q, idx) =>
        resolveQuestionAnswer(q, draftsToSubmit[idx] || { selectedIndices: [], customText: '', useCustom: false })
          .length > 0,
    );
    if (!ready) return;
    if (questions.length === 1) {
      const q = questions[0];
      const d = draftsToSubmit[0] || { selectedIndices: [], customText: '', useCustom: false };
      if (q.kind === 'confirm') {
        const confirmed = d.selectedIndices.includes(0);
        resolveUIPrompt(prompt.requestId, confirmed, confirmed ? 'yes' : 'no');
        return;
      }
      resolveUIPrompt(prompt.requestId, true, resolveQuestionAnswer(q, d));
      return;
    }

    const answers = questions.map((q, idx) => ({
      question: q.question,
      answer: resolveQuestionAnswer(q, draftsToSubmit[idx] || { selectedIndices: [], customText: '', useCustom: false }),
    }));
    resolveUIPrompt(prompt.requestId, true, JSON.stringify({ answers }));
  };

  const handleSubmit = () => submitDrafts(drafts);

  const selectOptionRow = (optIdx: number, autoAdvance = false) => {
    setFocusedRow(optIdx);
    const next = drafts.slice();
    const base = next[pageIdx] || { selectedIndices: [], customText: '', useCustom: false };
    if (currentQ.multiSelect) {
      const exists = base.selectedIndices.includes(optIdx);
      next[pageIdx] = {
        ...base,
        selectedIndices: exists
          ? base.selectedIndices.filter((i) => i !== optIdx)
          : [...base.selectedIndices, optIdx].sort((a, b) => a - b),
      };
      setDrafts(next);
      return;
    }

    next[pageIdx] = {
      ...base,
      selectedIndices: [optIdx],
      useCustom: false,
    };
    setDrafts(next);

    if (autoAdvance) {
      if (pageIdx < questions.length - 1) {
        setPageIdx(pageIdx + 1);
        return;
      }
      const firstUnanswered = questions.findIndex(
        (q, idx) =>
          resolveQuestionAnswer(q, next[idx] || { selectedIndices: [], customText: '', useCustom: false }).length === 0,
      );
      if (firstUnanswered === -1) {
        submitDrafts(next);
      } else {
        setPageIdx(firstUnanswered);
      }
    }
  };

  const focusRowElement = (rowIdx: number) => {
    setFocusedRow(rowIdx);
    if (rowIdx === customRowIdx) {
      customInputRef.current?.focus();
    } else {
      rowBtnRefs.current[rowIdx]?.focus();
    }
  };

  const handleCardKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.nativeEvent.isComposing) return;
    const target = e.target as HTMLElement | null;
    const inCustomInput = target === customInputRef.current;

    if (e.key === 'Escape') {
      e.preventDefault();
      resolveUIPrompt(prompt.requestId, false, '', true);
      return;
    }

    if (rowCount === 0) return;

    if (e.key === 'ArrowDown' || (e.key === 'Tab' && !e.shiftKey)) {
      e.preventDefault();
      const next = (focusedRow + 1) % rowCount;
      focusRowElement(next);
      return;
    }

    if (e.key === 'ArrowUp' || (e.key === 'Tab' && e.shiftKey)) {
      e.preventDefault();
      const prev = (focusedRow - 1 + rowCount) % rowCount;
      focusRowElement(prev);
      return;
    }

    if (inCustomInput) {
      if (e.key === 'Enter' && currentDraft.customText.trim()) {
        e.preventDefault();
        if (questions.length > 1 && pageIdx < questions.length - 1 && !allAnswered) {
          setPageIdx((p) => Math.min(questions.length - 1, p + 1));
        } else {
          handleSubmit();
        }
      }
      return;
    }

    if (e.key === ' ' || e.key === 'Enter') {
      if (focusedRow === customRowIdx) {
        e.preventDefault();
        customInputRef.current?.focus();
        return;
      }
      if (focusedRow >= 0 && focusedRow < currentQ.options.length) {
        e.preventDefault();
        const alreadySelected = !currentQ.multiSelect && currentDraft.selectedIndices.includes(focusedRow);
        if (e.key === 'Enter' && alreadySelected) {
          if (questions.length > 1 && pageIdx < questions.length - 1 && !allAnswered) {
            setPageIdx((p) => Math.min(questions.length - 1, p + 1));
          } else if (allAnswered) {
            handleSubmit();
          }
          return;
        }
        selectOptionRow(focusedRow, e.key === 'Enter');
      }
    }
  };

  return (
    <div
      ref={cardRef}
      tabIndex={-1}
      data-testid="inline-question-card"
      onKeyDown={handleCardKeyDown}
      className="nex-bottom-dock mx-auto w-full max-w-4xl rounded-2xl border border-border bg-card px-5 py-4 text-foreground outline-none composer-shadow"
    >
      {/* Header row: optional tag pill + question + < 1 / N > pager */}
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2.5">
            {currentQ.header && (
              <span
                data-testid="question-card-header"
                className="inline-flex shrink-0 items-center rounded-full border border-border bg-surface px-2.5 py-0.5 text-ui-xs font-medium text-foreground-subtle"
              >
                {currentQ.header}
              </span>
            )}
            <h3 data-testid="question-card-title" className="text-[15px] font-semibold leading-snug text-foreground">
              {currentQ.question}
            </h3>
            {currentQ.multiSelect && (
              <span className="text-ui-xs text-foreground-subtlest">
                {formatMsg(locale, 'questionCard.multiSelectHint')}
              </span>
            )}
          </div>
          {currentQ.message && (
            <p className="mt-1.5 text-ui-sm leading-relaxed text-foreground-subtle">{currentQ.message}</p>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-1 text-ui-sm tabular-nums text-foreground-subtlest">
          <button
            type="button"
            data-testid="question-pager-prev"
            aria-label={formatMsg(locale, 'questionCard.prevQuestion')}
            disabled={pageIdx === 0}
            onClick={() => setPageIdx((p) => Math.max(0, p - 1))}
            className="flex size-6 items-center justify-center rounded-md transition-colors hover:bg-hover hover:text-foreground disabled:opacity-35 disabled:hover:bg-transparent"
          >
            <ChevronLeft className="size-3.5" />
          </button>
          <span data-testid="question-pager-indicator" className="px-1">
            {pageIdx + 1} / {questions.length}
          </span>
          <button
            type="button"
            data-testid="question-pager-next"
            aria-label={formatMsg(locale, 'questionCard.nextQuestion')}
            disabled={pageIdx >= questions.length - 1}
            onClick={() => setPageIdx((p) => Math.min(questions.length - 1, p + 1))}
            className="flex size-6 items-center justify-center rounded-md transition-colors hover:bg-hover hover:text-foreground disabled:opacity-35 disabled:hover:bg-transparent"
          >
            <ChevronRight className="size-3.5" />
          </button>
        </div>
      </div>

      {/* Numbered Options List + Inline Custom Input */}
      <div
        role="listbox"
        aria-multiselectable={currentQ.multiSelect}
        className="mt-3.5 space-y-0.5"
      >
        {currentQ.options.map((opt, idx) => {
          const isSelected = !currentDraft.useCustom && currentDraft.selectedIndices.includes(idx);
          const isFocused = focusedRow === idx;
          return (
            <button
              key={`${pageIdx}_${idx}_${opt.label}`}
              ref={(el) => {
                rowBtnRefs.current[idx] = el;
              }}
              type="button"
              role="option"
              aria-selected={isSelected}
              data-testid={`question-option-${idx}`}
              onClick={() => selectOptionRow(idx, true)}
              onFocus={() => setFocusedRow(idx)}
              className={`flex w-full items-center gap-3 rounded-xl px-2.5 py-2 text-left transition-colors outline-none ${
                isSelected
                  ? 'bg-selected'
                  : isFocused
                    ? 'bg-hover/70'
                    : 'hover:bg-hover/60'
              } ${isFocused ? 'ring-1 ring-border-hover' : ''}`}
            >
              <span className="w-5 shrink-0 text-right text-ui-base tabular-nums text-foreground-subtlest">
                {idx + 1}.
              </span>
              <span className="min-w-0 flex-1 flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
                <span className="text-ui-base font-semibold text-foreground">{opt.label}</span>
                {opt.description && (
                  <span className="text-ui-base text-foreground-subtle">{opt.description}</span>
                )}
              </span>
              {isSelected && <Check className="size-4 shrink-0 text-foreground" />}
            </button>
          );
        })}

        {currentQ.allowCustom && (
          <div
            onClick={() => {
              setFocusedRow(customRowIdx);
              customInputRef.current?.focus();
            }}
            className={`flex items-center gap-3 rounded-xl px-2.5 py-2 transition-colors ${
              currentDraft.useCustom && currentDraft.customText.trim()
                ? 'bg-selected'
                : focusedRow === customRowIdx
                  ? 'bg-hover/50'
                  : 'hover:bg-hover/40'
            } ${focusedRow === customRowIdx ? 'ring-1 ring-border-hover' : ''}`}
          >
            <span className="w-5 shrink-0 text-right text-ui-base tabular-nums text-foreground-subtlest">
              {currentQ.options.length + 1}.
            </span>
            <input
              ref={customInputRef}
              type="text"
              data-testid="question-custom-input"
              value={currentDraft.customText}
              placeholder={currentQ.placeholder || formatMsg(locale, 'questionCard.customPlaceholder')}
              onFocus={() => setFocusedRow(customRowIdx)}
              onChange={(e) => {
                const nextVal = e.target.value;
                updateDraft(pageIdx, (prev) => ({
                  selectedIndices: currentQ.multiSelect ? prev.selectedIndices : nextVal.trim() ? [] : prev.selectedIndices,
                  customText: nextVal,
                  useCustom: Boolean(nextVal.trim()),
                }));
              }}
              className="min-w-0 flex-1 bg-transparent text-ui-base text-foreground placeholder-foreground-subtlest outline-none"
            />
          </div>
        )}
      </div>

      {/* Footer: Keyboard Hint + Dismiss & Submit */}
      <div className="mt-4 flex flex-wrap items-center justify-between gap-3 pt-0.5">
        <div className="flex min-w-0 items-center gap-2 text-ui-sm text-foreground-subtlest">
          <Info className="size-4 shrink-0" />
          <span className="leading-snug">{formatMsg(locale, 'questionCard.keyboardHint')}</span>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <button
            type="button"
            data-testid="question-dismiss-btn"
            onClick={() => resolveUIPrompt(prompt.requestId, false, '', true)}
            className="h-8 rounded-lg border border-border bg-background px-3.5 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover"
          >
            {formatMsg(locale, 'questionCard.dismiss')}
          </button>
          <button
            type="button"
            data-testid="question-submit-btn"
            disabled={!allAnswered}
            onClick={handleSubmit}
            className="h-8 rounded-lg bg-foreground px-3.5 text-ui-sm font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-35"
          >
            {formatMsg(locale, 'questionCard.submit')}
          </button>
        </div>
      </div>
    </div>
  );
}

export interface PendingPlanApproval {
  key: string;
  toolCallId: string;
  title: string;
  markdown: string;
}

export function InlinePlanApprovalCard({
  plan,
  defaultApproveMode = 'interactive',
  onApprove,
  onRevise,
  onDismiss,
}: {
  plan: PendingPlanApproval;
  defaultApproveMode?: 'interactive' | 'full_access';
  onApprove: (mode: 'interactive' | 'full_access') => void;
  onRevise: (feedback: string) => void;
  onDismiss: () => void;
}) {
  const locale = useNexStore((s) => s.locale);

  const [selectedOption, setSelectedOption] = useState<number | null>(0);
  const [customText, setCustomText] = useState('');
  const [focusedRow, setFocusedRow] = useState<number>(0);
  const [expanded, setExpanded] = useState(false);
  const [copied, setCopied] = useState(false);
  const [isOverflowing, setIsOverflowing] = useState(false);
  const [canScrollDown, setCanScrollDown] = useState(false);

  const cardRef = useRef<HTMLDivElement | null>(null);
  const planScrollRef = useRef<HTMLDivElement | null>(null);
  const customInputRef = useRef<HTMLInputElement | null>(null);
  const rowBtnRefs = useRef<Array<HTMLButtonElement | null>>([]);

  const options = useMemo(() => {
    const interactiveOpt = {
      mode: 'interactive' as const,
      testId: 'plan-option-interactive',
      label: formatMsg(locale, 'planCard.approveInteractive'),
      description: formatMsg(locale, 'planCard.approveInteractiveDesc'),
    };
    const fullAccessOpt = {
      mode: 'full_access' as const,
      testId: 'plan-option-full-access',
      label: formatMsg(locale, 'planCard.approveFullAccess'),
      description: formatMsg(
        locale,
        defaultApproveMode === 'full_access'
          ? 'planCard.resumeFullAccessDesc'
          : 'planCard.approveFullAccessDesc',
      ),
    };
    return defaultApproveMode === 'full_access'
      ? [fullAccessOpt, interactiveOpt]
      : [interactiveOpt, fullAccessOpt];
  }, [locale, defaultApproveMode]);

  const rowCount = options.length + 1;
  const customRowIdx = options.length;
  const planMarkdown = plan.markdown.trim();
  const planTitle = plan.title.trim() || formatMsg(locale, 'planCard.defaultTitle');
  const hasLongTextHeuristic = planMarkdown.length > 280 || planMarkdown.split('\n').length > 6;

  useEffect(() => {
    setSelectedOption(0);
    setCustomText('');
    setFocusedRow(0);
    setExpanded(false);
    setCopied(false);
    cardRef.current?.focus();
  }, [plan.key]);

  const updateScrollMetrics = useCallback(() => {
    const el = planScrollRef.current;
    if (!el) {
      setIsOverflowing(false);
      setCanScrollDown(false);
      return;
    }
    const overflow = el.scrollHeight > el.clientHeight + 4;
    setIsOverflowing(overflow);
    setCanScrollDown(overflow && el.scrollTop + el.clientHeight < el.scrollHeight - 6);
  }, []);

  useEffect(() => {
    updateScrollMetrics();
    const el = planScrollRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(() => updateScrollMetrics());
    ro.observe(el);
    return () => ro.disconnect();
  }, [planMarkdown, expanded, updateScrollMetrics]);

  const canSubmit = selectedOption !== null || customText.trim().length > 0;

  const submitOption = (optIdx: number) => {
    const chosen = options[optIdx];
    if (!chosen) return;
    onApprove(chosen.mode);
  };

  const handleSubmit = () => {
    const trimmed = customText.trim();
    if (trimmed) {
      onRevise(trimmed);
      return;
    }
    if (selectedOption !== null) {
      submitOption(selectedOption);
    }
  };

  const focusRowElement = (rowIdx: number) => {
    setFocusedRow(rowIdx);
    if (rowIdx === customRowIdx) {
      customInputRef.current?.focus();
    } else {
      rowBtnRefs.current[rowIdx]?.focus();
    }
  };

  const handleCardKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.nativeEvent.isComposing) return;
    const target = e.target as HTMLElement | null;
    const inCustomInput = target === customInputRef.current;
    const inPlanContent = Boolean(target && planScrollRef.current?.contains(target));

    if (e.key === 'Escape') {
      e.preventDefault();
      onDismiss();
      return;
    }

    if (inPlanContent && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
      return;
    }

    if (e.key === 'ArrowDown' || (e.key === 'Tab' && !e.shiftKey)) {
      e.preventDefault();
      focusRowElement((focusedRow + 1) % rowCount);
      return;
    }

    if (e.key === 'ArrowUp' || (e.key === 'Tab' && e.shiftKey)) {
      e.preventDefault();
      focusRowElement((focusedRow - 1 + rowCount) % rowCount);
      return;
    }

    if (inCustomInput) {
      if (e.key === 'Enter' && customText.trim()) {
        e.preventDefault();
        onRevise(customText.trim());
      }
      return;
    }

    if (e.key === ' ' || e.key === 'Enter') {
      if (focusedRow === customRowIdx) {
        e.preventDefault();
        customInputRef.current?.focus();
        return;
      }
      if (focusedRow >= 0 && focusedRow < options.length) {
        e.preventDefault();
        setSelectedOption(focusedRow);
        setCustomText('');
        if (e.key === 'Enter') {
          submitOption(focusedRow);
        }
      }
    }
  };

  const showExpandToggle = expanded || isOverflowing || hasLongTextHeuristic;

  return (
    <div
      ref={cardRef}
      tabIndex={-1}
      data-testid="inline-plan-approval-card"
      onKeyDown={handleCardKeyDown}
      className="nex-bottom-dock mx-auto flex max-h-[min(82vh,760px)] w-full max-w-4xl flex-col rounded-2xl border border-border bg-card px-5 py-4 text-foreground outline-none composer-shadow"
    >
      {/* Header row matching InlineQuestionCard */}
      <div className="flex shrink-0 items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2.5">
            <span
              data-testid="plan-card-badge"
              className="inline-flex shrink-0 items-center gap-1 rounded-full border border-violet-500/30 bg-violet-500/10 px-2.5 py-0.5 text-ui-xs font-medium text-violet-700 dark:text-violet-300"
            >
              <ListTodo className="size-3" />
              <span>{formatMsg(locale, 'planCard.badge')}</span>
            </span>
            <h3 data-testid="plan-card-title" className="text-[15px] font-semibold leading-snug text-foreground">
              {formatMsg(locale, 'planCard.question')}
            </h3>
          </div>
        </div>
      </div>

      {/* Height-controlled scrollable plan content container */}
      {planMarkdown && (
        <div
          data-testid="plan-card-document"
          className="mt-3 flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-border bg-surface/60"
        >
          <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border/70 bg-surface/90 px-3.5 py-1.5">
            <div className="flex min-w-0 items-center gap-1.5">
              <FileText className="size-3.5 shrink-0 text-foreground-subtlest" />
              <span
                data-testid="plan-card-doc-title"
                className="min-w-0 truncate text-ui-sm font-medium text-foreground"
              >
                {planTitle}
              </span>
            </div>
            <div className="flex shrink-0 items-center gap-1">
              <button
                type="button"
                data-testid="plan-card-copy-btn"
                title={formatMsg(locale, 'planCard.copyPlan')}
                onClick={() => {
                  void navigator.clipboard?.writeText(planMarkdown);
                  setCopied(true);
                  window.setTimeout(() => setCopied(false), 1400);
                }}
                className="inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-ui-xs text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
              >
                {copied ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
                <span>{copied ? formatMsg(locale, 'common.copied') : formatMsg(locale, 'common.copy')}</span>
              </button>
              {showExpandToggle && (
                <button
                  type="button"
                  data-testid="plan-card-expand-btn"
                  aria-expanded={expanded}
                  title={formatMsg(locale, expanded ? 'planCard.collapse' : 'planCard.expand')}
                  onClick={() => setExpanded((v) => !v)}
                  className="inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-ui-xs text-foreground-subtlest transition-colors hover:bg-hover hover:text-foreground"
                >
                  {expanded ? <Minimize2 className="size-3" /> : <Maximize2 className="size-3" />}
                  <span>{formatMsg(locale, expanded ? 'planCard.collapse' : 'planCard.expand')}</span>
                </button>
              )}
            </div>
          </div>

          <div className="relative min-h-0 flex-1 overflow-hidden">
            <div
              ref={planScrollRef}
              data-testid="plan-card-content"
              data-expanded={expanded ? 'true' : 'false'}
              onScroll={updateScrollMetrics}
              className={`overflow-y-auto overflow-x-hidden overscroll-contain px-4 py-3 ${
                expanded ? 'max-h-[min(52vh,460px)]' : 'max-h-[min(30vh,240px)]'
              }`}
            >
              <MarkdownRenderer content={planMarkdown} compact />
            </div>
            {canScrollDown && (
              <div
                aria-hidden="true"
                data-testid="plan-card-scroll-fade"
                className="pointer-events-none absolute inset-x-0 bottom-0 h-8 bg-gradient-to-t from-surface to-transparent"
              />
            )}
          </div>
        </div>
      )}

      {/* Numbered Options List + Inline Revision Input matching InlineQuestionCard */}
      <div role="listbox" className="mt-3 shrink-0 space-y-0.5">
        {options.map((opt, idx) => {
          const isSelected = customText.trim().length === 0 && selectedOption === idx;
          const isFocused = focusedRow === idx;
          return (
            <button
              key={opt.mode}
              ref={(el) => {
                rowBtnRefs.current[idx] = el;
              }}
              type="button"
              role="option"
              aria-selected={isSelected}
              data-testid={opt.testId}
              onClick={() => {
                setFocusedRow(idx);
                setSelectedOption(idx);
                setCustomText('');
                submitOption(idx);
              }}
              onFocus={() => setFocusedRow(idx)}
              className={`flex w-full items-center gap-3 rounded-xl px-2.5 py-2 text-left transition-colors outline-none ${
                isSelected ? 'bg-selected' : isFocused ? 'bg-hover/70' : 'hover:bg-hover/60'
              } ${isFocused ? 'ring-1 ring-border-hover' : ''}`}
            >
              <span className="w-5 shrink-0 text-right text-ui-base tabular-nums text-foreground-subtlest">
                {idx + 1}.
              </span>
              <span className="min-w-0 flex-1 flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
                <span className="text-ui-base font-semibold text-foreground">{opt.label}</span>
                <span className="text-ui-base text-foreground-subtle">{opt.description}</span>
              </span>
              {isSelected && <Check className="size-4 shrink-0 text-foreground" />}
            </button>
          );
        })}

        <div
          onClick={() => {
            setFocusedRow(customRowIdx);
            customInputRef.current?.focus();
          }}
          className={`flex items-center gap-3 rounded-xl px-2.5 py-2 transition-colors ${
            customText.trim()
              ? 'bg-selected'
              : focusedRow === customRowIdx
                ? 'bg-hover/50'
                : 'hover:bg-hover/40'
          } ${focusedRow === customRowIdx ? 'ring-1 ring-border-hover' : ''}`}
        >
          <span className="w-5 shrink-0 text-right text-ui-base tabular-nums text-foreground-subtlest">
            {options.length + 1}.
          </span>
          <input
            ref={customInputRef}
            type="text"
            data-testid="plan-custom-input"
            value={customText}
            placeholder={formatMsg(locale, 'planCard.revisePlaceholder')}
            onFocus={() => setFocusedRow(customRowIdx)}
            onChange={(e) => {
              const nextVal = e.target.value;
              setCustomText(nextVal);
              if (nextVal.trim()) {
                setSelectedOption(null);
              } else if (selectedOption === null) {
                setSelectedOption(0);
              }
            }}
            className="min-w-0 flex-1 bg-transparent text-ui-base text-foreground placeholder-foreground-subtlest outline-none"
          />
        </div>
      </div>

      {/* Footer matching InlineQuestionCard */}
      <div className="mt-3.5 flex shrink-0 flex-wrap items-center justify-between gap-3 pt-0.5">
        <div className="flex min-w-0 items-center gap-2 text-ui-sm text-foreground-subtlest">
          <Info className="size-4 shrink-0" />
          <span className="leading-snug">{formatMsg(locale, 'questionCard.keyboardHint')}</span>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <button
            type="button"
            data-testid="plan-dismiss-btn"
            onClick={onDismiss}
            className="h-8 rounded-lg border border-border bg-background px-3.5 text-ui-sm font-medium text-foreground transition-colors hover:bg-hover"
          >
            {formatMsg(locale, 'questionCard.dismiss')}
          </button>
          <button
            type="button"
            data-testid="plan-submit-btn"
            disabled={!canSubmit}
            onClick={handleSubmit}
            className="h-8 rounded-lg bg-foreground px-3.5 text-ui-sm font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-35"
          >
            {formatMsg(locale, 'questionCard.submit')}
          </button>
        </div>
      </div>
    </div>
  );
}
