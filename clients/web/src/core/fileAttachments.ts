import type { ComposerFileAttachment } from './types';

export const ATTACHED_FILES_HEADER = '[Attached files]';

export interface ParsedUserAttachedFile {
  path: string;
  name: string;
}

/**
 * Joins a workspace root path with a runner-returned relative path when the runner
 * did not supply an explicit `abs_path`.
 */
export function joinWorkspacePath(base: string | undefined, rel: string): string {
  const cleanRel = rel.trim();
  if (!cleanRel) return '';
  if (cleanRel.startsWith('/') || /^[a-zA-Z]:[\\/]/.test(cleanRel)) {
    return cleanRel;
  }
  const cleanBase = (base || '').trim();
  if (!cleanBase) return cleanRel;
  const sep = cleanBase.includes('\\') && !cleanBase.includes('/') ? '\\' : '/';
  const trimmedBase = cleanBase.replace(/[/\\]+$/, '');
  const trimmedRel = cleanRel.replace(/^[/\\]+/, '');
  return `${trimmedBase}${sep}${trimmedRel}`;
}

/**
 * Appends ready file attachments as a structured `[Attached files]` block so the model
 * immediately receives exact runner filesystem paths instead of guessing or searching.
 */
export function formatPromptWithAttachedFiles(
  text: string,
  files?: ComposerFileAttachment[],
): string {
  const ready = (files || []).filter(
    (f) => f.status === 'done' && Boolean((f.absPath || f.relPath || '').trim()),
  );
  if (ready.length === 0) return text;
  const lines = ready.map((f) => `- ${(f.absPath || f.relPath || '').trim()}`);
  const block = `${ATTACHED_FILES_HEADER}\n${lines.join('\n')}`;
  const trimmed = text.trimEnd();
  if (!trimmed) return block;
  return `${trimmed}\n\n${block}`;
}

/**
 * Extracts a trailing or standalone `[Attached files]` block from a user message so the UI
 * can render compact file chips above the message bubble while preserving the full prompt text.
 */
export function splitAttachedFilesFromUserText(text: string): {
  bodyText: string;
  attachedFiles: ParsedUserAttachedFile[];
} {
  if (!text || !text.includes(ATTACHED_FILES_HEADER)) {
    return { bodyText: text, attachedFiles: [] };
  }
  const trimmedEnd = text.trimEnd();
  const re = /(?:^|\r?\n\r?\n)\[Attached files\]\r?\n((?:- [^\r\n]+(?:\r?\n|$))+)$/;
  const match = re.exec(trimmedEnd);
  if (!match) {
    return { bodyText: text, attachedFiles: [] };
  }
  const rawLines = match[1]
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean);
  if (rawLines.length === 0 || rawLines.some((line) => !line.startsWith('- '))) {
    return { bodyText: text, attachedFiles: [] };
  }
  const attachedFiles: ParsedUserAttachedFile[] = rawLines
    .map((line) => line.slice(2).trim())
    .filter(Boolean)
    .map((path) => ({
      path,
      name: path.split(/[\\/]/).filter(Boolean).pop() || path,
    }));
  if (attachedFiles.length === 0) {
    return { bodyText: text, attachedFiles: [] };
  }
  const bodyText = trimmedEnd.slice(0, match.index).trimEnd();
  return { bodyText, attachedFiles };
}

/**
 * Converts a `file://` URI into a decoded local filesystem path.
 */
export function parseFileUriToPath(uri: string): string | null {
  const trimmed = uri.trim();
  if (!/^file:\/\//i.test(trimmed)) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== 'file:') return null;
    let pathname = decodeURIComponent(parsed.pathname);
    // Windows file:///C:/foo -> C:/foo
    if (/^\/[a-zA-Z]:\//.test(pathname)) {
      pathname = pathname.slice(1);
    }
    return pathname || null;
  } catch {
    return null;
  }
}

export function extractPathsFromUriList(uriList: string): string[] {
  if (!uriList) return [];
  const paths: string[] = [];
  for (const rawLine of uriList.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith('#')) continue;
    const p = parseFileUriToPath(line);
    if (p) paths.push(p);
  }
  return paths;
}

export function isLikelyLocalPath(raw: string): boolean {
  const trimmed = raw.trim().replace(/^["']|["']$/g, '');
  if (!trimmed || /[\r\n]/.test(trimmed)) return false;
  return /^\/.+/.test(trimmed) || /^~[\\/].+/.test(trimmed) || /^[a-zA-Z]:[\\/].+/.test(trimmed);
}

/**
 * Probes whether a 0-byte, MIME-less `File` object is actually an OS directory handle.
 * Browsers & WKWebView expose pasted/dropped folders as unreadable 0-byte `File` objects,
 * whereas genuine empty files succeed when reading a 1-byte slice.
 */
export async function isUnreadableDirectoryFile(file: File): Promise<boolean> {
  if (file.size > 0 || Boolean(file.type)) return false;
  try {
    const slice = file.slice(0, 1);
    if (typeof slice.arrayBuffer === 'function') {
      await slice.arrayBuffer();
      return false;
    }
    await new Promise<void>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve();
      reader.onerror = () => reject(reader.error || new Error('Unreadable file'));
      reader.readAsArrayBuffer(slice);
    });
    return false;
  } catch {
    return true;
  }
}

export function formatFileSize(bytes?: number): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes < 0) return '';
  if (bytes < 1024) return `${bytes} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${Math.max(1, Math.round(kb))} KB`;
  const mb = kb / 1024;
  return `${mb >= 10 ? Math.round(mb) : mb.toFixed(1)} MB`;
}
