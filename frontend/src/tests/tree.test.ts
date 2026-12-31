import { describe, expect, it } from 'vitest';
import { gen, property } from '@anomaly/tear/pbt';
import { propTest } from '@anomaly/tear/pbt/vitest';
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

// A small alphabet deliberately generates shared directory prefixes. File names
// carry a suffix that never occurs in directory names, so all manifests are valid.
const filePath = gen.tuple(
  gen.array(gen.constantFrom('alpha', 'beta', 'gamma'), { minLength: 0, maxLength: 3 }),
  gen.int({ min: 0, max: 5 })
).map(([dirs, index]) => [...dirs, `file${index}.txt`].join('/'));

function parents(path: string): string[] {
  const parts = path.split('/');
  return parts.slice(0, -1).map((_, index) => parts.slice(0, index + 1).join('/'));
}

propTest('file tree preserves manifest, hierarchy and expansion visibility', property(
  gen.uniqueArray(filePath, { minLength: 0, maxLength: 14 }),
  gen.array(gen.bool(), { minLength: 1, maxLength: 8 }),
  (paths, expanded) => {
    const entries: FileEntry[] = paths.map((path, index) => ({
      path,
      sha256: index.toString(16).padStart(64, '0'),
      size: index + 1,
      mime: 'text/plain'
    }));
    const tree = buildTree(entries);
    const expectedDirs = [...new Set(paths.flatMap(parents))].sort();
    expect(allDirectoryPaths(tree).sort()).toEqual(expectedDirs);

    const fullRows = flattenTree(tree, new Set(expectedDirs));
    expect(fullRows.filter((row) => row.dir).map((row) => row.path).sort()).toEqual(expectedDirs);
    expect(fullRows.filter((row) => !row.dir).map((row) => row.entry)
      .sort((a, b) => (a?.path ?? '').localeCompare(b?.path ?? '')))
      .toEqual([...entries].sort((a, b) => a.path.localeCompare(b.path)));
    const expectedPaths = [...paths, ...expectedDirs].sort();
    expect(fullRows.map((row) => row.path).sort()).toEqual(expectedPaths);

    const previousSibling = new Map<string, (typeof fullRows)[number]>();
    for (const row of fullRows) {
      const ancestors = parents(row.path);
      expect(row.depth).toBe(ancestors.length);
      expect(row.name).toBe(row.path.split('/').at(-1));
      const parent = ancestors.at(-1) ?? '';
      const previous = previousSibling.get(parent);
      if (previous) {
        expect(previous.dir || !row.dir).toBe(true);
        if (previous.dir === row.dir) expect(previous.name.localeCompare(row.name)).toBeLessThan(0);
      }
      previousSibling.set(parent, row);
    }

    const open = new Set(expectedDirs.filter((_, index) => expanded[index % expanded.length]));
    const visiblePaths = expectedPaths.filter((path) => parents(path).every((parent) => open.has(parent)));
    const rows = flattenTree(tree, open);
    expect(rows.map((row) => row.path).sort()).toEqual(visiblePaths);
    expect(rows).toEqual(fullRows.filter((row) => parents(row.path).every((parent) => open.has(parent))));
  }
));
