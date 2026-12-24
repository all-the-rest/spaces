import type { PatchRequest } from './types';

export function splitLines(text: string): string[] {
  if (!text) return [];
  const parts = text.replace(/\r\n/g, '\n').split('\n');
  if (parts.length > 0 && parts[parts.length - 1] === '') parts.pop();
  return parts;
}

function commonPrefix(a: string[], b: string[]): number {
  let i = 0;
  while (i < a.length && i < b.length && a[i] === b[i]) i++;
  return i;
}

function commonSuffix(a: string[], b: string[], limit: number): number {
  let i = 0;
  while (
    i < limit &&
    i < a.length &&
    i < b.length &&
    a[a.length - 1 - i] === b[b.length - 1 - i]
  ) {
    i++;
  }
  return i;
}

// Generates a standard unified diff with up to 3 lines of context, compatible with Go's ParseUnifiedDiff.
export function generateUnifiedDiff(path: string, before: string, after: string, context = 3): string {
  const oldLines = splitLines(before);
  const newLines = splitLines(after);
  const prefix = commonPrefix(oldLines, newLines);
  const suffix = commonSuffix(oldLines, newLines, Math.min(oldLines.length - prefix, newLines.length - prefix));
  const beforeCtx = Math.min(context, prefix);
  const afterCtx = Math.min(context, suffix);

  const removed = oldLines.slice(prefix, oldLines.length - suffix);
  const added = newLines.slice(prefix, newLines.length - suffix);
  if (removed.length === 0 && added.length === 0) return '';

  const oldStart = prefix - beforeCtx + 1;
  const newStart = prefix - beforeCtx + 1;
  const oldCount = beforeCtx + removed.length + afterCtx;
  const newCount = beforeCtx + added.length + afterCtx;
  const lines: string[] = [
    `--- a/${path}`,
    `+++ b/${path}`,
    `@@ -${oldStart},${oldCount} +${newStart},${newCount} @@`
  ];
  for (const l of oldLines.slice(prefix - beforeCtx, prefix)) lines.push(` ${l}`);
  for (const l of removed) lines.push(`-${l}`);
  for (const l of added) lines.push(`+${l}`);
  for (const l of oldLines.slice(oldLines.length - suffix, oldLines.length - suffix + afterCtx)) {
    lines.push(` ${l}`);
  }
  return lines.join('\n') + '\n';
}

export function buildSavePatch(
  path: string,
  before: string | null,
  after: string,
  baseSHA256 = ''
): PatchRequest | null {
  if (before === null) {
    return { operations: [{ path, op: 'create', content: after }] };
  }
  if (before === after) return null;
  const unifiedDiff = generateUnifiedDiff(path, before, after);
  return unifiedDiff ? { unified_diff: unifiedDiff, base_sha256: baseSHA256 } : null;
}

export function buildDeletePatch(path: string): PatchRequest {
  return { operations: [{ path, op: 'remove_file' }] };
}

export type DiffLineKind = 'add' | 'del' | 'hunk' | 'meta' | 'context';

export interface DiffLine {
  kind: DiffLineKind;
  text: string;
}

export function parseDiffLines(diff: string): DiffLine[] {
  const normalized = diff.replace(/\r\n/g, '\n').replace(/\n$/, '');
  if (!normalized) return [];
  return normalized.split('\n').map((text): DiffLine => {
    if (text.startsWith('+') && !text.startsWith('+++')) return { kind: 'add', text };
    if (text.startsWith('-') && !text.startsWith('---')) return { kind: 'del', text };
    if (text.startsWith('@@')) return { kind: 'hunk', text };
    if (text.startsWith('---') || text.startsWith('+++') || text.startsWith('diff ')) {
      return { kind: 'meta', text };
    }
    return { kind: 'context', text };
  });
}
