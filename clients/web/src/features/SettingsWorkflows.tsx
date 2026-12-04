import { Code2, FileText, Plus, Trash2, Workflow } from 'lucide-react';
import { useState } from 'react';
import { apiFetch } from '../core/protocol';
import { useNexStore } from '../core/store';
import { WorkflowRecord } from '../core/types';
import { formatMsg } from '../i18n/messages';

const DEFAULT_PROMPT_BODY = `Describe the steps the agent should follow for {{args}}.`;
const DEFAULT_CODE_BODY = `// Dynamic workflow (TS/JS)\nconst out = wf.step("check", () => wf.bash("git status -s"));\nwf.log("done");\nreturn out;`;

export function SettingsWorkflows({ onFlash }: { onFlash: (msg: string) => void }) {
  const locale = useNexStore((s) => s.locale);
  const workflows = useNexStore((s) => s.workflows);
  const refreshRegistries = useNexStore((s) => s.refreshRegistries);

  const [editingId, setEditingId] = useState<string>('');
  const [name, setName] = useState('');
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [kind, setKind] = useState<'prompt' | 'code'>('prompt');
  const [thinkingEffort, setThinkingEffort] = useState('');
  const [body, setBody] = useState(DEFAULT_PROMPT_BODY);
  const [enabled, setEnabled] = useState(true);
  const [saving, setSaving] = useState(false);

  const resetForm = () => {
    setEditingId('');
    setName('');
    setTitle('');
    setDescription('');
    setKind('prompt');
    setThinkingEffort('');
    setBody(DEFAULT_PROMPT_BODY);
    setEnabled(true);
  };

  const startEdit = (wf: WorkflowRecord) => {
    setEditingId(wf.id);
    setName(wf.name);
    setTitle(wf.title || '');
    setDescription(wf.description || '');
    setKind(wf.kind === 'code' ? 'code' : 'prompt');
    setThinkingEffort(wf.thinking_effort || '');
    setBody(wf.body || '');
    setEnabled(wf.enabled);
  };

  const handleSave = async () => {
    const cleanName = name.trim().replace(/^\/+/, '').toLowerCase();
    if (!cleanName) return;
    setSaving(true);
    try {
      await apiFetch('/api/v1/workflows', {
        method: 'POST',
        body: JSON.stringify({
          id: editingId || undefined,
          name: cleanName,
          title: title.trim(),
          description: description.trim(),
          kind,
          thinking_effort: thinkingEffort,
          body,
          enabled,
        }),
      });
      await refreshRegistries();
      resetForm();
      onFlash(formatMsg(locale, 'workflows.saved'));
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (wf: WorkflowRecord) => {
    await apiFetch(`/api/v1/workflows/${encodeURIComponent(wf.id)}`, { method: 'DELETE' });
    await refreshRegistries();
    if (editingId === wf.id) resetForm();
    onFlash(formatMsg(locale, 'workflows.deleted'));
  };

  const handleToggle = async (wf: WorkflowRecord) => {
    await apiFetch('/api/v1/workflows', {
      method: 'POST',
      body: JSON.stringify({ ...wf, enabled: !wf.enabled }),
    });
    await refreshRegistries();
  };

  return (
    <div className="space-y-6" data-testid="settings-workflows-section">
      <div className="rounded-xl border border-border bg-card p-4">
        <div className="mb-3 flex items-center justify-between">
          <div className="flex items-center gap-2 text-ui-sm font-medium text-foreground">
            <Workflow className="size-4 text-brand-blue" />
            <span>{formatMsg(locale, editingId ? 'workflows.editTitle' : 'workflows.createTitle')}</span>
          </div>
          {editingId && (
            <button
              type="button"
              onClick={resetForm}
              className="text-ui-xs text-foreground-subtlest hover:text-foreground"
            >
              {formatMsg(locale, 'common.cancel')}
            </button>
          )}
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <label className="mb-1 block text-ui-xs text-foreground-subtle">{formatMsg(locale, 'workflows.nameLabel')}</label>
            <input
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="release-check"
              className="h-8 w-full rounded-lg border border-border bg-background px-2.5 font-mono text-ui-xs text-foreground outline-none focus:border-brand-blue"
            />
          </div>
          <div>
            <label className="mb-1 block text-ui-xs text-foreground-subtle">{formatMsg(locale, 'workflows.kindLabel')}</label>
            <select
              value={kind}
              onChange={(e) => {
                const nextKind = e.target.value === 'code' ? 'code' : 'prompt';
                setKind(nextKind);
                if (!editingId && (body === DEFAULT_PROMPT_BODY || body === DEFAULT_CODE_BODY)) {
                  setBody(nextKind === 'code' ? DEFAULT_CODE_BODY : DEFAULT_PROMPT_BODY);
                }
              }}
              className="h-8 w-full rounded-lg border border-border bg-background px-2.5 text-ui-xs text-foreground outline-none focus:border-brand-blue"
            >
              <option value="prompt">{formatMsg(locale, 'workflows.kindPrompt')}</option>
              <option value="code">{formatMsg(locale, 'workflows.kindCode')}</option>
            </select>
          </div>
          <div>
            <label className="mb-1 block text-ui-xs text-foreground-subtle">{formatMsg(locale, 'workflows.descLabel')}</label>
            <input
              type="text"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={formatMsg(locale, 'workflows.descPlaceholder')}
              className="h-8 w-full rounded-lg border border-border bg-background px-2.5 text-ui-xs text-foreground outline-none focus:border-brand-blue"
            />
          </div>
          <div>
            <label className="mb-1 block text-ui-xs text-foreground-subtle">{formatMsg(locale, 'workflows.thinkingLabel')}</label>
            <select
              value={thinkingEffort}
              onChange={(e) => setThinkingEffort(e.target.value)}
              className="h-8 w-full rounded-lg border border-border bg-background px-2.5 text-ui-xs text-foreground outline-none focus:border-brand-blue"
            >
              <option value="">{formatMsg(locale, 'workflows.thinkingDefault')}</option>
              <option value="low">low</option>
              <option value="medium">medium</option>
              <option value="high">high</option>
            </select>
          </div>
        </div>

        <div className="mt-3">
          <label className="mb-1 block text-ui-xs text-foreground-subtle">
            {formatMsg(locale, kind === 'code' ? 'workflows.codeBodyLabel' : 'workflows.promptBodyLabel')}
          </label>
          <textarea
            rows={6}
            value={body}
            onChange={(e) => setBody(e.target.value)}
            className="w-full rounded-lg border border-border bg-background p-2.5 font-mono text-ui-xs text-foreground outline-none focus:border-brand-blue"
          />
        </div>

        <div className="mt-3 flex items-center justify-between">
          <label className="flex cursor-pointer items-center gap-2 text-ui-xs text-foreground-subtle">
            <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
            <span>{formatMsg(locale, 'workflows.enabledLabel')}</span>
          </label>
          <button
            type="button"
            disabled={saving || !name.trim()}
            onClick={() => void handleSave()}
            className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-foreground px-3 text-ui-xs font-medium text-background transition-opacity hover:opacity-90 disabled:opacity-50"
          >
            <Plus className="size-3.5" />
            <span>{formatMsg(locale, editingId ? 'common.save' : 'workflows.addBtn')}</span>
          </button>
        </div>
      </div>

      <div className="space-y-2">
        <div className="text-ui-xs font-medium text-foreground-subtle">
          {formatMsg(locale, 'workflows.listTitle', { count: workflows.length })}
        </div>
        {workflows.length === 0 ? (
          <div className="rounded-xl border border-dashed border-border px-4 py-6 text-center text-ui-xs text-foreground-subtlest">
            {formatMsg(locale, 'workflows.emptyHint')}
          </div>
        ) : (
          workflows.map((wf) => (
            <div
              key={wf.id}
              className="flex items-center justify-between gap-3 rounded-xl border border-border bg-card px-3.5 py-2.5"
            >
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2">
                  {wf.kind === 'code' ? (
                    <Code2 className="size-3.5 shrink-0 text-brand-blue" />
                  ) : (
                    <FileText className="size-3.5 shrink-0 text-foreground-subtle" />
                  )}
                  <span className="font-mono text-ui-xs font-semibold text-foreground">/{wf.name}</span>
                  <span className="rounded bg-surface px-1.5 py-0.5 text-[10px] text-foreground-subtlest">
                    {wf.kind}
                  </span>
                </div>
                {wf.description && (
                  <p className="mt-0.5 truncate text-ui-xs text-foreground-subtle">{wf.description}</p>
                )}
              </div>
              <div className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={wf.enabled}
                  onChange={() => void handleToggle(wf)}
                  aria-label={wf.name}
                />
                <button
                  type="button"
                  onClick={() => startEdit(wf)}
                  className="rounded-md border border-border px-2 py-1 text-ui-xs text-foreground-subtle hover:bg-hover hover:text-foreground"
                >
                  {formatMsg(locale, 'common.edit')}
                </button>
                <button
                  type="button"
                  onClick={() => void handleDelete(wf)}
                  className="rounded-md p-1 text-foreground-subtlest hover:bg-hover hover:text-destructive"
                  aria-label={wf.name}
                >
                  <Trash2 className="size-3.5" />
                </button>
              </div>
            </div>
          ))
        )}
      </div>
    </div>
  );
}
