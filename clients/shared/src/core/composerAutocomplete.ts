import { formatMsg, type LocaleCode } from '../i18n';
import type { PluginRecord, SkillRecord, WorkflowRecord } from './types';

export interface ComposerSlashCommand {
  command: string;
  insertText: string;
  badge: string;
  description: string;
  group: 'builtin' | 'workflow' | 'plugin' | 'skill';
}

export interface ComposerAutocompleteTrigger {
  kind: 'mention' | 'slash' | 'session';
  query: string;
  replaceStart: number;
  replaceEnd: number;
}

/**
 * Detects an active `/command`, `@file`, or `#session` trigger before the cursor.
 */
export function detectComposerAutocomplete(
  text: string,
  cursor: number,
): ComposerAutocompleteTrigger | null {
  const safeCursor = Math.max(0, Math.min(cursor, text.length));
  const before = text.slice(0, safeCursor);

  // Leading `/command` autocomplete (only on the first token)
  const slashMatch = /^\/([^\s]*)$/.exec(before);
  if (slashMatch) {
    return {
      kind: 'slash',
      query: slashMatch[1] || '',
      replaceStart: 0,
      replaceEnd: safeCursor,
    };
  }

  // Inline `@file` mention autocomplete (at start or after whitespace)
  const mentionMatch = /(?:^|\s)@([^\s@]*)$/.exec(before);
  if (mentionMatch) {
    const query = mentionMatch[1] || '';
    const atPos = safeCursor - query.length - 1;
    return {
      kind: 'mention',
      query,
      replaceStart: atPos,
      replaceEnd: safeCursor,
    };
  }

  // Inline `#session` conversation reference autocomplete
  const sessionMatch = /(?:^|\s)#([^\s#]*)$/.exec(before);
  if (sessionMatch) {
    const query = sessionMatch[1] || '';
    const hashPos = safeCursor - query.length - 1;
    return {
      kind: 'session',
      query,
      replaceStart: hashPos,
      replaceEnd: safeCursor,
    };
  }

  return null;
}

/**
 * Builds the unified `/` slash command list from built-ins, enabled plugins,
 * workspace + server workflows, and enabled skills.
 */
export function buildComposerSlashCommands(params: {
  locale: LocaleCode;
  plugins?: PluginRecord[];
  workflows?: WorkflowRecord[];
  workspaceWorkflows?: WorkflowRecord[];
  skills?: SkillRecord[];
}): ComposerSlashCommand[] {
  const { locale, plugins = [], workflows = [], workspaceWorkflows = [], skills = [] } = params;
  const list: ComposerSlashCommand[] = [
    {
      command: '/goal',
      insertText: '/goal ',
      badge: formatMsg(locale, 'chat.builtIn'),
      group: 'builtin',
      description: formatMsg(locale, 'chat.goalDrivenThoroughExecutionLoop'),
    },
    {
      command: '/plan',
      insertText: '/plan ',
      badge: formatMsg(locale, 'chat.builtIn'),
      group: 'builtin',
      description: formatMsg(locale, 'chat.switchToPlanModeExplore'),
    },
    {
      command: '/schedule',
      insertText: '/schedule ',
      badge: formatMsg(locale, 'chat.builtIn'),
      group: 'builtin',
      description: formatMsg(locale, 'chat.scheduleAutomationDesc'),
    },
    {
      command: '/compact',
      insertText: '/compact ',
      badge: formatMsg(locale, 'chat.builtIn'),
      group: 'builtin',
      description: formatMsg(locale, 'chat.compactConversationContextOptionalFocus'),
    },
    {
      command: '/grill-me',
      insertText: '/grill-me ',
      badge: formatMsg(locale, 'chat.workflowBadge'),
      group: 'workflow',
      description: formatMsg(locale, 'chat.workflowGrillMeDesc'),
    },
    {
      command: '/boost',
      insertText: '/boost ',
      badge: formatMsg(locale, 'chat.workflowBadge'),
      group: 'workflow',
      description: formatMsg(locale, 'chat.workflowBoostDesc'),
    },
    {
      command: '/swarm',
      insertText: '/swarm ',
      badge: formatMsg(locale, 'chat.workflowBadge'),
      group: 'workflow',
      description: formatMsg(locale, 'chat.workflowSwarmDesc'),
    },
    {
      command: '/workflow',
      insertText: '/workflow ',
      badge: formatMsg(locale, 'chat.workflowBadge'),
      group: 'workflow',
      description: formatMsg(locale, 'chat.workflowRunDesc'),
    },
  ];

  const seen = new Set(list.map((c) => c.command));
  for (const pl of plugins) {
    if (!pl.enabled || !pl.source_ts) continue;
    const re =
      /registerCommand\(\s*["']([^"']+)["'](?:\s*,\s*\{[\s\S]*?description\s*:\s*["']([^"']*)["'])?/g;
    let m: RegExpExecArray | null;
    while ((m = re.exec(pl.source_ts)) !== null) {
      const name = '/' + m[1].replace(/^\/+/, '');
      if (seen.has(name)) continue;
      seen.add(name);
      list.push({
        command: name,
        insertText: `${name} `,
        badge: pl.name || 'Plugin',
        group: 'plugin',
        description: m[2] || formatMsg(locale, 'chat.pluginCommandFrom', { name: pl.name }),
      });
    }
  }

  for (const wf of [...workspaceWorkflows, ...workflows]) {
    if (!wf.enabled || !wf.name) continue;
    const cmd = `/${wf.name}`;
    if (seen.has(cmd)) continue;
    seen.add(cmd);
    list.push({
      command: cmd,
      insertText: `${cmd} `,
      badge: formatMsg(locale, 'chat.workflowBadge'),
      group: 'workflow',
      description: wf.description || wf.title || wf.name,
    });
  }

  for (const sk of skills) {
    if (!sk.enabled || !sk.name) continue;
    const cmd = `/${sk.name}`;
    if (seen.has(cmd)) continue;
    seen.add(cmd);
    list.push({
      command: cmd,
      insertText: formatMsg(locale, 'chat.useSkill', { name: sk.name }),
      badge: 'Skill',
      group: 'skill',
      description: sk.description || sk.name,
    });
  }

  return list;
}
