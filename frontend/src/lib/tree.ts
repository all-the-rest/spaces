import type { FileEntry } from './types';

export interface TreeNode {
  name: string;
  path: string;
  dir: boolean;
  children: TreeNode[];
  entry?: FileEntry;
}

export function normalizeUploadPath(path: string): string {
  const parts: string[] = [];
  for (const part of path.replace(/\\/g, '/').split('/')) {
    if (!part || part === '.') continue;
    if (part === '..') parts.pop();
    else parts.push(part);
  }
  return parts.join('/');
}

export function buildTree(entries: FileEntry[]): TreeNode[] {
  const root: TreeNode = { name: '', path: '', dir: true, children: [] };
  for (const entry of entries) {
    const parts = entry.path.split('/').filter(Boolean);
    let current = root;
    let acc = '';
    parts.forEach((part, index) => {
      acc = acc ? `${acc}/${part}` : part;
      const isFile = index === parts.length - 1;
      let node = current.children.find((c) => c.name === part && c.dir === !isFile);
      if (!node) {
        node = { name: part, path: acc, dir: !isFile, children: [] };
        current.children.push(node);
      }
      if (isFile) {
        node.entry = entry;
      }
      current = node;
    });
  }
  const sort = (nodes: TreeNode[]) => {
    nodes.sort((a, b) => (a.dir === b.dir ? a.name.localeCompare(b.name) : a.dir ? -1 : 1));
    for (const node of nodes) sort(node.children);
  };
  sort(root.children);
  return root.children;
}

export function flattenTree(nodes: TreeNode[], openDirs: Set<string>): Array<TreeNode & { depth: number }> {
  const out: Array<TreeNode & { depth: number }> = [];
  const walk = (list: TreeNode[], depth: number) => {
    for (const node of list) {
      out.push({ ...node, depth });
      if (node.dir && openDirs.has(node.path)) walk(node.children, depth + 1);
    }
  };
  walk(nodes, 0);
  return out;
}

export function allDirectoryPaths(nodes: TreeNode[]): string[] {
  const dirs: string[] = [];
  const walk = (list: TreeNode[]) => {
    for (const node of list) {
      if (node.dir) {
        dirs.push(node.path);
        walk(node.children);
      }
    }
  };
  walk(nodes);
  return dirs;
}

export interface NamedFile {
  path: string;
  file: File;
}

export function filesFromFileList(list: FileList | File[]): NamedFile[] {
  return Array.from(list).map((file) => {
    const rel = (file as File & { webkitRelativePath?: string }).webkitRelativePath || file.name;
    return { path: normalizeUploadPath(rel), file };
  });
}

// Recursively walks dropped directories via the DataTransferItem entry API.
export async function filesFromDataTransfer(dt: DataTransfer): Promise<NamedFile[]> {
  const items = Array.from(dt.items);
  const entries: FileSystemEntry[] = [];
  for (const item of items) {
    if (item.kind !== 'file') continue;
    const entry = item.webkitGetAsEntry?.();
    if (entry) entries.push(entry);
  }
  if (entries.length === 0) return filesFromFileList(dt.files);

  const result: NamedFile[] = [];
  const walkEntry = (entry: FileSystemEntry, prefix: string): Promise<void> =>
    new Promise((resolve) => {
      if (entry.isFile) {
        (entry as FileSystemFileEntry).file(
          (file) => {
            result.push({ path: normalizeUploadPath(`${prefix}/${file.name}`), file });
            resolve();
          },
          () => resolve()
        );
        return;
      }
      if (entry.isDirectory) {
        const reader = (entry as FileSystemDirectoryEntry).createReader();
        const nextPrefix = prefix ? `${prefix}/${entry.name}` : entry.name;
        const readBatch = (): void => {
          reader.readEntries(
            (batch) => {
              if (batch.length === 0) {
                resolve();
                return;
              }
              void Promise.all(batch.map((child) => walkEntry(child, nextPrefix))).then(readBatch);
            },
            () => resolve()
          );
        };
        readBatch();
        return;
      }
      resolve();
    });

  await Promise.all(entries.map((entry) => walkEntry(entry, '')));
  return result;
}
