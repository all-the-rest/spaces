<script lang="ts">
  import { api } from '../api';
  import { buildDeletePatch, buildSavePatch } from '../diff';
  import { errorMessage, formatBytes } from '../format';
  import { i18n } from '../i18n.svelte';
  import {
    allDirectoryPaths,
    buildTree,
    filesFromDataTransfer,
    filesFromFileList,
    flattenTree,
    normalizeUploadPath,
    type NamedFile,
    type TreeNode
  } from '../tree';
  import { uploadProjectFile } from '../upload';
  import type { FileRange, Manifest, Notify } from '../types';

  let {
    projectID,
    notify,
    onchanged
  }: { projectID: string; notify: Notify; onchanged: () => void } = $props();

  const t = i18n.t;

  let manifest = $state<Manifest>([]);
  let loading = $state(false);
  let filter = $state('');
  let openDirs = $state<Set<string>>(new Set());
  let selected = $state('');
  let isNewFile = $state(false);
  let before = $state<string | null>(null);
  let baseSHA = $state('');
  let draft = $state('');
  let editorBusy = $state(false);
  let uploading = $state(false);
  let uploadStates = $state<Record<string, string>>({});
  let dragOver = $state(false);
  let rangeView = $state<FileRange | null>(null);
  let newPath = $state('');
  let fileInput: HTMLInputElement;
  let dirInput: HTMLInputElement;

  const tree = $derived(buildTree(manifest));
  const visibleRows = $derived(
    flattenTree(tree, openDirs).filter(
      (row) => !filter.trim() || row.path.toLowerCase().includes(filter.trim().toLowerCase())
    )
  );
  const selectedEntry = $derived(manifest.find((e) => e.path === selected));
  const isText = $derived(
    isNewFile || !selectedEntry || /^(text\/|application\/(json|javascript|xml)|image\/svg)/i.test(selectedEntry.mime) ||
      /\.(txt|html?|css|js|mjs|json|xml|svg|md|ya?ml|toml|csv|ini|conf|php|py|sh)$/i.test(selectedEntry.path)
  );
  const dirty = $derived(isNewFile ? Boolean(newPath.trim()) : before !== null && draft !== before);

  async function load(keepSelection = true) {
    const requested = projectID;
    loading = true;
    try {
      const loaded = await api.files(requested);
      if (requested !== projectID) return;
      manifest = loaded;
      openDirs = new Set(allDirectoryPaths(tree));
      if (keepSelection && selected && !isNewFile) {
        if (manifest.some((e) => e.path === selected)) {
          await openFile(selected);
        } else {
          closeEditor();
        }
      }
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      loading = false;
    }
  }

  // Initial load when the project changes.
  $effect(() => {
    void projectID;
    selected = '';
    closeEditor();
    manifest = [];
    void load(false);
  });

  function closeEditor() {
    selected = '';
    isNewFile = false;
    before = null;
    baseSHA = '';
    draft = '';
    rangeView = null;
  }

  async function openFile(path: string) {
    const requestedProject = projectID;
    selected = path;
    isNewFile = false;
    rangeView = null;
    const entry = manifest.find((e) => e.path === path);
    if (!entry) return;
    if (
      !/^(text\/|application\/(json|javascript|xml)|image\/svg)/i.test(entry.mime) &&
      !/\.(txt|html?|css|js|mjs|json|xml|svg|md|ya?ml|toml|csv|ini|conf|php|py|sh)$/i.test(path)
    ) {
      before = null;
      draft = '';
      baseSHA = '';
      return;
    }
    try {
      const content = await api.fileContent(requestedProject, path);
      if (requestedProject !== projectID || selected !== path) return;
      before = content;
      draft = content;
      baseSHA = entry.sha256;
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  function toggleDir(node: TreeNode) {
    const next = new Set(openDirs);
    if (next.has(node.path)) next.delete(node.path);
    else next.add(node.path);
    openDirs = next;
  }

  function startNewFile() {
    selected = '';
    isNewFile = true;
    newPath = '';
    before = null;
    baseSHA = '';
    draft = '';
    rangeView = null;
  }

  async function save() {
    const path = isNewFile ? normalizeUploadPath(newPath) : selected;
    if (!path) {
      notify(t('notify.pathRequired'), 'warn');
      return;
    }
    const patch = buildSavePatch(path, before, draft, baseSHA);
    if (!patch) {
      notify(t('notify.noChanges'));
      return;
    }
    editorBusy = true;
    try {
      const result = await api.applyPatch(projectID, patch);
      notify(t('notify.saved', { revision: result.revision ?? '—' }));
      isNewFile = false;
      selected = path;
      await load(false);
      await openFile(path);
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      editorBusy = false;
    }
  }

  async function deleteSelected() {
    if (!selected || isNewFile) return;
    if (!confirm(t('confirm.deleteFile', { path: selected }))) return;
    editorBusy = true;
    try {
      const result = await api.applyPatch(projectID, buildDeletePatch(selected));
      notify(t('notify.deleted', { revision: result.revision ?? '—' }));
      closeEditor();
      await load(false);
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      editorBusy = false;
    }
  }

  async function loadRange() {
    if (!selected) return;
    try {
      rangeView = await api.fileRange(projectID, selected, 1, 200);
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  async function handleFiles(items: NamedFile[]) {
    if (items.length === 0) return;
    uploading = true;
    uploadStates = {};
    let ok = 0;
    for (const item of items) {
      try {
        await uploadProjectFile(projectID, item, (path, state) => {
          uploadStates = { ...uploadStates, [path]: state };
        });
        ok++;
      } catch (err) {
        uploadStates = { ...uploadStates, [item.path]: t('notify.uploadError', { message: errorMessage(err) }) };
      }
    }
    uploading = false;
    notify(t('notify.uploaded', { ok, total: items.length }), ok === items.length ? 'info' : 'warn');
    await load();
    onchanged();
  }

  function onDrop(event: DragEvent) {
    event.preventDefault();
    dragOver = false;
    if (!event.dataTransfer) return;
    void filesFromDataTransfer(event.dataTransfer).then(handleFiles);
  }
</script>

<div class="grid" style="grid-template-columns: minmax(16rem, 1fr) minmax(20rem, 1.6fr); align-items: start;">
  <div class="stack">
    <div class="card">
      <div class="card-head">
        <h3>{t('files.title')}</h3>
        <button type="button" class="btn btn-sm" onclick={startNewFile}>{t('files.newFileBtn')}</button>
      </div>
      <div class="field" style="margin-bottom: 0.65rem;">
        <label for="file-filter">{t('files.filterPath')}</label>
        <input id="file-filter" type="search" bind:value={filter} placeholder="index.html, assets/…" />
      </div>
      {#if loading && manifest.length === 0}
        <p class="muted small">{t('files.loading')}</p>
      {:else if visibleRows.length === 0}
        <p class="muted small">{t('files.empty')}</p>
      {:else}
        <div role="tree" aria-label={t('files.treeAria')}>
          {#each visibleRows as row (row.path)}
            <button
              type="button"
              role="treeitem"
              aria-selected={!isNewFile && selected === row.path}
              aria-expanded={row.dir ? openDirs.has(row.path) : undefined}
              class="tree-row"
              style={`padding-left: ${0.4 + row.depth * 0.9}rem`}
              onclick={() => (row.dir ? toggleDir(row) : openFile(row.path))}
            >
              <span class="tree-toggle">{row.dir ? (openDirs.has(row.path) ? '▾' : '▸') : '·'}</span>
              <span style="overflow: hidden; text-overflow: ellipsis; white-space: nowrap;">{row.name}</span>
              {#if !row.dir && row.entry}
                <span class="spacer"></span>
                <span class="muted small mono">{formatBytes(row.entry.size)}</span>
              {/if}
            </button>
          {/each}
        </div>
      {/if}
    </div>

    <div class="card">
      <h3>{t('files.uploadDirTitle')}</h3>
      <div
        class={dragOver ? 'dropzone over' : 'dropzone'}
        role="region"
        aria-label={t('files.dropAria')}
        ondragover={(e) => { e.preventDefault(); dragOver = true; }}
        ondragleave={() => (dragOver = false)}
        ondrop={onDrop}
      >
        <p class="small">{t('files.dropHint')}</p>
        <div class="row" style="justify-content: center;">
          <button type="button" class="btn btn-sm" disabled={uploading} onclick={() => fileInput.click()}>
            {t('files.chooseFiles')}
          </button>
          <button type="button" class="btn btn-sm" disabled={uploading} onclick={() => dirInput.click()}>
            {t('files.chooseDir')}
          </button>
        </div>
        <input
          bind:this={fileInput}
          type="file"
          multiple
          hidden
          onchange={(e) => {
            if (e.currentTarget.files) void handleFiles(filesFromFileList(e.currentTarget.files));
            e.currentTarget.value = '';
          }}
        />
        <input
          bind:this={dirInput}
          type="file"
          multiple
          webkitdirectory
          hidden
          onchange={(e) => {
            if (e.currentTarget.files) void handleFiles(filesFromFileList(e.currentTarget.files));
            e.currentTarget.value = '';
          }}
        />
      </div>
      {#if Object.keys(uploadStates).length > 0}
        <div class="small mono" style="margin-top: 0.65rem;">
          {#each Object.entries(uploadStates) as [path, state]}
            <div>{path}: {state}</div>
          {/each}
        </div>
      {/if}
    </div>
  </div>

  <div class="card">
    {#if isNewFile}
      <div class="card-head">
        <h3>{t('files.newTitle')}</h3>
        <button type="button" class="btn btn-sm" onclick={closeEditor}>{t('action.cancel')}</button>
      </div>
      <div class="field" style="margin-bottom: 0.75rem;">
        <label for="new-file-path">{t('label.path')}</label>
        <input id="new-file-path" bind:value={newPath} placeholder="assets/style.css" />
      </div>
      <textarea class="editor" bind:value={draft} aria-label={t('files.contentAria')} placeholder={t('files.contentPlaceholder')}></textarea>
      <div class="row" style="margin-top: 0.75rem;">
        <button type="button" class="btn-primary" disabled={editorBusy || !newPath.trim()} onclick={save}>{t('action.create')}</button>
      </div>
    {:else if !selected}
      <div class="empty">{t('files.selectOrCreate')}</div>
    {:else if !isText}
      <div class="card-head">
        <h3 class="mono">{selected}</h3>
        <span class="badge">{t('files.binary')}</span>
      </div>
      <p class="muted small">
        {selectedEntry?.mime || 'application/octet-stream'} · {formatBytes(selectedEntry?.size ?? 0)} · SHA-256
        <span class="mono">{selectedEntry?.sha256.slice(0, 16)}…</span>
      </p>
      <a
        class="btn"
        href={`/api/v1/projects/${encodeURIComponent(projectID)}/files/content?${new URLSearchParams({ path: selected })}`}
        target="_blank"
        rel="noopener noreferrer"
      >
        {t('files.openExt')}
      </a>
    {:else}
      <div class="card-head">
        <h3 class="mono">{selected}</h3>
        <span class="spacer"></span>
        <span class="badge">{dirty ? t('status.unsaved') : t('status.saved')}</span>
      </div>
      <textarea
        class="editor"
        bind:value={draft}
        aria-label={t('files.contentOf', { path: selected })}
        spellcheck="false"
      ></textarea>
      <div class="row" style="margin-top: 0.75rem;">
        <button type="button" class="btn-primary" disabled={editorBusy || !dirty} onclick={save}>
          {t('action.savePatch')}
        </button>
        <button type="button" disabled={editorBusy || !dirty} onclick={() => (draft = before ?? '')}>
          {t('action.discard')}
        </button>
        <button type="button" class="btn-danger btn-sm" disabled={editorBusy} onclick={deleteSelected}>
          {t('action.delete')}
        </button>
        <button type="button" class="btn btn-sm" onclick={loadRange}>{t('action.lineView')}</button>
      </div>
      {#if rangeView}
        <div class="diff" style="margin-top: 0.85rem;" aria-label={t('files.numberedLines')}>
          {#each rangeView.lines as line, i}
            <span class="diff-line"><span class="muted">{rangeView.from + i}</span> {line}</span>
          {/each}
          <span class="diff-line muted">{t('files.totalLines', { count: rangeView.total_lines })}</span>
        </div>
      {/if}
    {/if}
  </div>
</div>
