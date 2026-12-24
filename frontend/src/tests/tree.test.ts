import { describe, expect, it } from 'vitest';
import { allDirectoryPaths, buildTree, flattenTree, normalizeUploadPath } from '../lib/tree';
import type { FileEntry } from '../lib/types';

const manifest: FileEntry[] = [
  { path: 'assets/app.css', sha256: 'a', size: 10, mime: 'text/css' },
  { path: 'assets/img/logo.svg', sha256: 'b', size: 20, mime: 'image/svg+xml' },
  { path: 'index.html', sha256: 'c', size: 30, mime: 'text/html' }
];

describe('file tree', () => {
  it('normalizes unsafe upload paths', () => {
    expect(normalizeUploadPath('/root//sub/../index.html')).toBe('root/index.html');
    expect(normalizeUploadPath('folder\\file.txt')).toBe('folder/file.txt');
    expect(normalizeUploadPath('../secret')).toBe('secret');
  });

  it('builds a sorted directory hierarchy with file entries', () => {
    const tree = buildTree(manifest);
    expect(tree.map((n) => n.name)).toEqual(['assets', 'index.html']);
    const assets = tree[0];
    expect(assets.dir).toBe(true);
    expect(assets.children.map((c) => c.name)).toEqual(['img', 'app.css']);
    expect(assets.children[1].entry?.sha256).toBe('a');
    expect(allDirectoryPaths(tree)).toEqual(['assets', 'assets/img']);
  });

  it('flattens only expanded directories', () => {
    const tree = buildTree(manifest);
    expect(flattenTree(tree, new Set()).map((n) => n.path)).toEqual(['assets', 'index.html']);
    const rows = flattenTree(tree, new Set(['assets', 'assets/img']));
    expect(rows.map((n) => n.path)).toEqual([
      'assets',
      'assets/img',
      'assets/img/logo.svg',
      'assets/app.css',
      'index.html'
    ]);
    expect(rows[1].depth).toBe(1);
  });
});
