import type { TodoItem, ToolCallCard } from './types';

function stripToolNamespace(raw: string): string {
  const trimmed = (raw || '').trim();
  const lower = trimmed.toLowerCase();
  for (const prefix of ['default_api:', 'mcp__nex__', 'nex__', 'functions.']) {
    if (lower.startsWith(prefix) && trimmed.length > prefix.length) {
      return trimmed.slice(prefix.length).trim();
    }
  }
  return trimmed;
}

const EXACT_TOOL_ALIASES: Record<string, string> = {
  read: 'read',
  read_file: 'read',
  view_file: 'read',
  view_file_outline: 'read',
  view_code_item: 'read',
  cat: 'read',
  open_file: 'read',
  file_read: 'read',
  read_notebook: 'read',

  write: 'write',
  write_file: 'write',
  write_to_file: 'write',
  create_file: 'write',
  save_file: 'write',
  file_write: 'write',

  edit: 'edit',
  edit_file: 'edit',
  multi_edit: 'edit',
  replace_file_content: 'edit',
  multi_replace_file_content: 'edit',
  apply_patch: 'edit',
  patch_file: 'edit',
  str_replace: 'edit',
  str_replace_editor: 'edit',
  update_file: 'edit',
  file_edit: 'edit',
  notebook_edit: 'edit',

  bash: 'bash',
  run_command: 'bash',
  exec_command: 'bash',
  shell: 'bash',
  shell_command: 'bash',
  execute_command: 'bash',
  run_shell_command: 'bash',
  terminal: 'bash',
  command_execution: 'bash',
  local_shell_call: 'bash',

  grep: 'grep',
  grep_search: 'grep',
  ripgrep: 'grep',
  rg: 'grep',
  search_code: 'grep',
  search_files: 'grep',
  text_search: 'grep',
  content_search: 'grep',
  code_search: 'grep',

  glob: 'glob',
  find_by_name: 'glob',
  find_files: 'glob',
  list_dir: 'glob',
  list_directory: 'glob',
  list_files: 'glob',
  ls: 'glob',
  directory_tree: 'glob',

  websearch: 'websearch',
  web_search: 'websearch',
  search_web: 'websearch',
  internet_search: 'websearch',
  google_search: 'websearch',

  webfetch: 'webfetch',
  web_fetch: 'webfetch',
  fetch_url: 'webfetch',
  read_url_content: 'webfetch',
  http_fetch: 'webfetch',
  curl_url: 'webfetch',

  todo_write: 'todo_write',
  update_steps: 'todo_write',
  update_plan: 'todo_write',
  write_todos: 'todo_write',
  set_plan: 'todo_write',

  todo_read: 'todo_read',
  read_todos: 'todo_read',

  subagent: 'subagent',
  invoke_subagent: 'subagent',
  task: 'subagent',
  agent: 'subagent',
  spawn_agent: 'subagent',
  launch_subagent: 'subagent',

  ask_user_question: 'ask_user_question',
  ask_question: 'ask_user_question',
  ask_user: 'ask_user_question',

  browser: 'browser',
  browser_action: 'browser',
  computer_browser: 'browser',

  task_output: 'task_output',
  command_status: 'task_output',
  task_stop: 'task_stop',
  codemode: 'codemode',
  publish_artifact: 'publish_artifact',
};

const COMPACT_TOOL_ALIASES: Record<string, string> = {
  readfile: 'read',
  viewfile: 'read',
  openfile: 'read',
  fileread: 'read',
  writefile: 'write',
  writetofile: 'write',
  createfile: 'write',
  savefile: 'write',
  filewrite: 'write',
  editfile: 'edit',
  multiedit: 'edit',
  replacefilecontent: 'edit',
  multireplacefilecontent: 'edit',
  applypatch: 'edit',
  patchfile: 'edit',
  strreplace: 'edit',
  strreplaceeditor: 'edit',
  updatefile: 'edit',
  fileedit: 'edit',
  notebookedit: 'edit',
  runcommand: 'bash',
  execcommand: 'bash',
  shellcommand: 'bash',
  executecommand: 'bash',
  runshellcommand: 'bash',
  commandexecution: 'bash',
  grepsearch: 'grep',
  searchcode: 'grep',
  searchfiles: 'grep',
  textsearch: 'grep',
  contentsearch: 'grep',
  codesearch: 'grep',
  findbyname: 'glob',
  findfiles: 'glob',
  listdir: 'glob',
  listdirectory: 'glob',
  listfiles: 'glob',
  directorytree: 'glob',
  websearch: 'websearch',
  searchweb: 'websearch',
  internetsearch: 'websearch',
  googlesearch: 'websearch',
  webfetch: 'webfetch',
  fetchurl: 'webfetch',
  readurlcontent: 'webfetch',
  httpfetch: 'webfetch',
  todowrite: 'todo_write',
  updatesteps: 'todo_write',
  updateplan: 'todo_write',
  writetodos: 'todo_write',
  setplan: 'todo_write',
  todoread: 'todo_read',
  readtodos: 'todo_read',
  invokesubagent: 'subagent',
  spawnagent: 'subagent',
  launchsubagent: 'subagent',
  askuserquestion: 'ask_user_question',
  askquestion: 'ask_user_question',
  askuser: 'ask_user_question',
};

/**
 * Maps ACP / external agent tool names (e.g. `read_file`, `edit_file`, `run_command`,
 * `update_steps`, `Bash`, `Read`, `mcp__nex__subagent`) onto canonical Nex tool names
 * so historical and live ACP traces render identically to native Nex runs.
 */
export function normalizeToolName(rawName: string): string {
  const cleaned = stripToolNamespace(rawName);
  if (!cleaned) return '';
  if (!/\s/.test(cleaned)) {
    const lower = cleaned.toLowerCase();
    if (EXACT_TOOL_ALIASES[lower]) return EXACT_TOOL_ALIASES[lower];
    const compact = lower.replace(/[_-]/g, '');
    if (COMPACT_TOOL_ALIASES[compact]) return COMPACT_TOOL_ALIASES[compact];
  }
  return cleaned;
}

function firstNonEmptyString(args: Record<string, unknown>, keys: readonly string[]): string {
  for (const key of keys) {
    const val = args[key];
    if (typeof val === 'string' && val.trim()) {
      return val.trim();
    }
  }
  return '';
}

function stripFileScheme(raw: string): string {
  const trimmed = raw.trim();
  if (!/^file:\/\//i.test(trimmed)) return trimmed;
  let rest = trimmed.replace(/^file:\/\/(?:localhost)?/i, '');
  const cut = rest.search(/[?#]/);
  if (cut >= 0) rest = rest.slice(0, cut);
  try {
    rest = decodeURIComponent(rest);
  } catch {
    // keep raw path if malformed escape sequence
  }
  if (/^\/[A-Za-z]:[\\/]/.test(rest)) {
    rest = rest.slice(1);
  }
  return rest.trim();
}

export function extractToolFilePath(args: Record<string, unknown>): string {
  const direct = firstNonEmptyString(args, [
    'file_path',
    'path',
    'Path',
    'FilePath',
    'TargetFile',
    'AbsolutePath',
    'AbsoluteFilePath',
    'file',
    'filename',
    'uri',
  ]);
  if (direct) return stripFileScheme(direct);
  if (Array.isArray(args.locations) && args.locations.length > 0) {
    const first = args.locations[0];
    if (first && typeof first === 'object') {
      const p = (first as Record<string, unknown>).path;
      if (typeof p === 'string' && p.trim()) return stripFileScheme(p);
    }
  }
  return '';
}

export function extractToolCommand(args: Record<string, unknown>): string {
  return firstNonEmptyString(args, [
    'command',
    'Command',
    'CommandLine',
    'command_line',
    'cmd',
    'Cmd',
    'script',
  ]);
}

export function extractToolPattern(args: Record<string, unknown>, canonicalTool?: string): string {
  const direct = firstNonEmptyString(args, [
    'pattern',
    'Pattern',
    'query',
    'Query',
    'regex',
    'search',
    'SearchQuery',
    'GlobPattern',
    'q',
  ]);
  if (direct) return direct;
  if (canonicalTool === 'glob') {
    return firstNonEmptyString(args, ['path', 'Path', 'SearchDirectory', 'DirectoryPath']);
  }
  return '';
}

export function extractToolUrl(args: Record<string, unknown>): string {
  return firstNonEmptyString(args, ['url', 'Url', 'URL', 'uri']);
}

export function extractToolSummary(args: Record<string, unknown>): string {
  return (
    extractToolFilePath(args) ||
    extractToolCommand(args) ||
    extractToolPattern(args) ||
    extractToolUrl(args) ||
    firstNonEmptyString(args, ['toolSummary', 'description', 'title', '_title', 'Prompt', 'prompt'])
  );
}

function normalizeTodoStatusValue(raw: unknown): TodoItem['status'] {
  if (typeof raw !== 'string') return 'pending';
  const s = raw.trim().toLowerCase();
  if (s === 'completed' || s === 'done' || s === 'finished' || s === 'success') return 'completed';
  if (s === 'in_progress' || s === 'in-progress' || s === 'running' || s === 'active') return 'in_progress';
  return 'pending';
}

export function extractToolTodos(args: Record<string, unknown>): TodoItem[] | null {
  const rawList =
    (Array.isArray(args.todos) ? args.todos : null) ??
    (Array.isArray(args.steps) ? args.steps : null) ??
    (Array.isArray(args.plan) ? args.plan : null) ??
    (Array.isArray(args.entries) ? args.entries : null);
  if (!rawList) return null;
  const out: TodoItem[] = [];
  for (const entry of rawList) {
    if (!entry || typeof entry !== 'object') continue;
    const rec = entry as Record<string, unknown>;
    const content = firstNonEmptyString(rec, ['content', 'title', 'step', 'description', 'text', 'name']);
    if (!content) continue;
    const rawPri = typeof rec.priority === 'string' ? rec.priority.trim().toLowerCase() : '';
    const priority = rawPri === 'high' || rawPri === 'medium' || rawPri === 'low' ? rawPri : undefined;
    const item: TodoItem = {
      content,
      status: normalizeTodoStatusValue(rec.status ?? rec.state),
    };
    if (priority) item.priority = priority;
    out.push(item);
  }
  return out;
}

export function computeDiffStats(diff?: string): { additions: number; deletions: number } {
  if (!diff) return { additions: 0, deletions: 0 };
  let additions = 0;
  let deletions = 0;
  const lines = diff.split('\n');
  for (const line of lines) {
    if (line.startsWith('+') && !line.startsWith('+++')) additions += 1;
    else if (line.startsWith('-') && !line.startsWith('---')) deletions += 1;
  }
  return { additions, deletions };
}

function splitLinesForDiff(s: string): string[] {
  if (!s) return [];
  const norm = s.replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  const lines = norm.split('\n');
  if (lines.length > 0 && lines[lines.length - 1] === '') lines.pop();
  return lines;
}

function formatSimpleDiffChunk(filePath: string, oldText: string, newText: string): { diff: string; additions: number; deletions: number } | null {
  if (oldText === newText) return null;
  const oldLines = splitLinesForDiff(oldText);
  const newLines = splitLinesForDiff(newText);
  let prefix = 0;
  while (prefix < oldLines.length && prefix < newLines.length && oldLines[prefix] === newLines[prefix]) {
    prefix++;
  }
  let oldEnd = oldLines.length;
  let newEnd = newLines.length;
  while (oldEnd > prefix && newEnd > prefix && oldLines[oldEnd - 1] === newLines[newEnd - 1]) {
    oldEnd--;
    newEnd--;
  }
  const removed = oldLines.slice(prefix, oldEnd);
  const added = newLines.slice(prefix, newEnd);
  if (removed.length === 0 && added.length === 0) return null;

  const ctxBefore = oldLines.slice(Math.max(0, prefix - 2), prefix);
  const ctxAfter = oldLines.slice(oldEnd, Math.min(oldLines.length, oldEnd + 2));
  const out: string[] = [];
  if (filePath) {
    out.push(`--- a/${filePath}`);
    out.push(`+++ b/${filePath}`);
  }
  out.push(`@@ -${Math.max(1, prefix - ctxBefore.length + 1)},${ctxBefore.length + removed.length + ctxAfter.length} +${Math.max(1, prefix - ctxBefore.length + 1)},${ctxBefore.length + added.length + ctxAfter.length} @@`);
  for (const l of ctxBefore) out.push(` ${l}`);
  for (const l of removed) out.push(`-${l}`);
  for (const l of added) out.push(`+${l}`);
  for (const l of ctxAfter) out.push(` ${l}`);
  return { diff: out.join('\n'), additions: added.length, deletions: removed.length };
}

function rawStringField(rec: Record<string, unknown>, keys: readonly string[]): string | undefined {
  for (const k of keys) {
    if (typeof rec[k] === 'string') return rec[k] as string;
  }
  return undefined;
}

export function synthesizeEditDiffFromArgs(
  canonicalName: string,
  args: Record<string, unknown>,
): { diff: string; additions: number; deletions: number } | null {
  const filePath = extractToolFilePath(args) || 'file';

  if (canonicalName === 'write') {
    const content = rawStringField(args, ['content', 'Content', 'CodeContent', 'text']);
    if (!content) return null;
    return formatSimpleDiffChunk(filePath, '', content);
  }

  if (canonicalName !== 'edit') return null;

  const oldSingle = rawStringField(args, ['Target', 'old_string', 'old_text', 'oldText', 'TargetContent']);
  const newSingle = rawStringField(args, ['Replacement', 'new_string', 'new_text', 'newText', 'ReplacementContent']);
  if (oldSingle !== undefined && newSingle !== undefined) {
    return formatSimpleDiffChunk(filePath, oldSingle, newSingle);
  }

  for (const listKey of ['Edits', 'edits', 'ReplacementChunks']) {
    const list = args[listKey];
    if (!Array.isArray(list) || list.length === 0) continue;
    const chunks: string[] = [];
    let additions = 0;
    let deletions = 0;
    for (const item of list) {
      if (!item || typeof item !== 'object') continue;
      const rec = item as Record<string, unknown>;
      const o = rawStringField(rec, ['Target', 'old_string', 'old_text', 'oldText', 'TargetContent']);
      const n = rawStringField(rec, ['Replacement', 'new_string', 'new_text', 'newText', 'ReplacementContent']);
      if (o === undefined || n === undefined) continue;
      const res = formatSimpleDiffChunk(filePath, o, n);
      if (res) {
        chunks.push(res.diff);
        additions += res.additions;
        deletions += res.deletions;
      }
    }
    if (chunks.length > 0) {
      return { diff: chunks.join('\n'), additions, deletions };
    }
  }

  return null;
}

export function resolveToolDiffInfo(
  tc: ToolCallCard,
  parsedArgs?: Record<string, unknown>,
): { diff?: string; additions: number; deletions: number } {
  const canonical = normalizeToolName(tc.name);
  if (tc.diff) {
    const hasExplicit = Boolean(tc.additions || tc.deletions);
    if (hasExplicit) {
      return { diff: tc.diff, additions: tc.additions || 0, deletions: tc.deletions || 0 };
    }
    const stats = computeDiffStats(tc.diff);
    return { diff: tc.diff, additions: stats.additions, deletions: stats.deletions };
  }
  if ((tc.additions || tc.deletions)) {
    return { diff: undefined, additions: tc.additions || 0, deletions: tc.deletions || 0 };
  }
  if (tc.status !== 'error' && (canonical === 'edit' || canonical === 'write')) {
    let args = parsedArgs;
    if (!args) {
      try {
        const parsed = JSON.parse(tc.argsText || '{}');
        args = parsed && typeof parsed === 'object' ? (parsed as Record<string, unknown>) : {};
      } catch {
        args = {};
      }
    }
    const synth = synthesizeEditDiffFromArgs(canonical, args);
    if (synth) return synth;
  }
  return { diff: undefined, additions: 0, deletions: 0 };
}
