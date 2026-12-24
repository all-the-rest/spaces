import { describe, expect, it } from 'vitest';
import {
  buildDeletePatch,
  buildSavePatch,
  generateUnifiedDiff,
  parseDiffLines,
  splitLines
} from '../lib/diff';
import { formatBytes, shareUrl } from '../lib/format';

describe('diff and patch helpers', () => {
  it('creates a valid unified diff with correct hunk counts', () => {
    const diff = generateUnifiedDiff('index.html', 'a\nb\nc\n', 'a\nB\nc\nd\n');
    const lines = splitLines(diff);
    expect(lines[0]).toBe('--- a/index.html');
    expect(lines[1]).toBe('+++ b/index.html');
    expect(lines[2]).toBe('@@ -1,3 +1,4 @@');
    expect(lines).toContain('-b');
    expect(lines).toContain('+B');
    expect(lines).toContain('+d');
  });

  it('returns an empty diff for identical content', () => {
    expect(generateUnifiedDiff('a.txt', 'x\n', 'x\n')).toBe('');
  });

  it('handles creation of a new file and deletion of an existing file', () => {
    expect(buildSavePatch('new.txt', null, 'hello\n')).toEqual({
      operations: [{ path: 'new.txt', op: 'create', content: 'hello\n' }]
    });
    expect(buildSavePatch('index.html', 'a\n', 'a\n')).toBeNull();
    expect(buildSavePatch('index.html', 'a\n', 'b\n', 'sha')).toMatchObject({
      base_sha256: 'sha',
      unified_diff: expect.stringContaining('-a')
    });
    expect(buildDeletePatch('old.txt')).toEqual({
      operations: [{ path: 'old.txt', op: 'remove_file' }]
    });
  });

  it('classifies diff lines for rendering', () => {
    const kinds = parseDiffLines('--- a/x\n+++ b/x\n@@ -1 +1 @@\n-old\n+new\n same\n').map((l) => l.kind);
    expect(kinds).toEqual(['meta', 'meta', 'hunk', 'del', 'add', 'context']);
  });
});

describe('format helpers', () => {
  it('formats byte sizes', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(1024)).toBe('1.0 KiB');
    expect(formatBytes(2 * 1024 * 1024)).toBe('2.0 MiB');
  });

  it('builds share URLs on configured share hosts', () => {
    expect(shareUrl('share.reisinger.pictures', 'tok123')).toBe(
      'https://share.reisinger.pictures/tok123/'
    );
    expect(shareUrl('https://share.example.test', 'tok123')).toBe(
      'https://share.example.test/tok123/'
    );
  });
});
