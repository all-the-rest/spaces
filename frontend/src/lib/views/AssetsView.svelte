<script lang="ts">
  import { api, toBase64 } from '../api';
  import { CLASSIFICATIONS, classificationLabel, errorMessage, formatBytes, formatDate } from '../format';
  import { i18n } from '../i18n.svelte';
  import { normalizeUploadPath } from '../tree';
  import Modal from '../components/Modal.svelte';
  import type { Asset, AssetVersion, FileInput, Notify, Project } from '../types';

  let {
    workspaceID,
    notify,
    onchanged
  }: {
    workspaceID: string;
    notify: Notify;
    onchanged: () => void;
  } = $props();

  const t = i18n.t;

  let assets = $state<Asset[]>([]);
  let projects = $state<Project[]>([]);
  let search = $state('');
  let tag = $state('');
  let showCreate = $state(false);
  let busy = $state(false);
  let versions = $state<AssetVersion[]>([]);
  let versionAsset = $state<Asset | null>(null);
  let attachAssetID = $state('');
  let attachProjectID = $state('');
  let attachTargetDir = $state('assets');
  let attachMode = $state('patch');
  let attachVersion = $state(0);

  let form = $state({
    name: '',
    description: '',
    group: '',
    classification: 'UNCLASSIFIED',
    tags: '',
    shared: false
  });
  let createFiles = $state<FileList | null>(null);
  let newVersionFiles = $state<FileList | null>(null);

  async function load() {
    try {
      const [a, p] = await Promise.all([
        api.assets(workspaceID, search.trim(), tag.trim()),
        api.projects('', '')
      ]);
      assets = a;
      projects = p;
      if (!attachProjectID && p.length > 0) attachProjectID = p[0].id;
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  $effect(() => {
    void workspaceID;
    void search;
    void tag;
    const handle = setTimeout(() => {
      if (workspaceID) void load();
    }, 180);
    return () => clearTimeout(handle);
  });

  async function filesToInputs(list: FileList | null): Promise<FileInput[]> {
    if (!list) return [];
    const out: FileInput[] = [];
    for (const file of Array.from(list)) {
      const rel = (file as File & { webkitRelativePath?: string }).webkitRelativePath || file.name;
      const bytes = new Uint8Array(await file.arrayBuffer());
      out.push({
        path: normalizeUploadPath(rel),
        content: toBase64(bytes),
        size: bytes.byteLength,
        mime: file.type || 'application/octet-stream'
      });
    }
    return out;
  }

  async function createAsset(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    try {
      await api.createAsset({
        workspace_id: workspaceID,
        name: form.name.trim(),
        description: form.description.trim(),
        group: form.group.trim(),
        classification: form.classification,
        tags: form.tags
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
        shared_across_workspaces: form.shared,
        files: await filesToInputs(createFiles)
      });
      notify(t('notify.assetCreated'));
      showCreate = false;
      form = { name: '', description: '', group: '', classification: 'UNCLASSIFIED', tags: '', shared: false };
      createFiles = null;
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function showVersions(asset: Asset) {
    versionAsset = asset;
    try {
      versions = await api.assetVersions(asset.id);
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  async function addVersion(event: SubmitEvent) {
    event.preventDefault();
    if (!versionAsset) return;
    busy = true;
    try {
      await api.createAssetVersion(versionAsset.id, await filesToInputs(newVersionFiles));
      notify(t('notify.assetVersionCreated'));
      newVersionFiles = null;
      await showVersions(versionAsset);
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function attach(event: SubmitEvent) {
    event.preventDefault();
    if (!attachAssetID || !attachProjectID) return;
    busy = true;
    try {
      const res = await api.attachAsset(attachProjectID, {
        asset_id: attachAssetID,
        target_dir: attachTargetDir.trim(),
        mode: attachMode,
        version: attachVersion
      });
      notify(t('notify.assetAttached', { revision: res.revision }));
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function instantiate(asset: Asset, slug: string) {
    const proposed = prompt(t('assets.slugPrompt'), slug);
    if (!proposed) return;
    busy = true;
    try {
      const created = await api.instantiateAsset(asset.id, {
        version: asset.latest_version || 1,
        workspace_id: workspaceID,
        slug: proposed.trim()
      });
      notify(t('notify.projectFromTemplate', { slug: created.slug }));
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }
</script>

<div class="page-head">
  <h1>{t('assets.title')}</h1>
  <button type="button" class="btn-primary" onclick={() => (showCreate = true)}>{t('assets.new')}</button>
</div>

<div class="card">
  <div class="row">
    <div class="field" style="flex: 2; min-width: 12rem;">
      <label for="asset-search">{t('label.search')}</label>
      <input id="asset-search" type="search" bind:value={search} placeholder={t('assets.searchPlaceholder')} />
    </div>
    <div class="field" style="flex: 1; min-width: 10rem;">
      <label for="asset-tag">{t('label.tag')}</label>
      <input id="asset-tag" bind:value={tag} placeholder={t('assets.tagPlaceholder')} />
    </div>
  </div>
</div>

<div class="card">
  {#if assets.length === 0}
    <div class="empty">{t('assets.empty')}</div>
  {:else}
    <div class="list">
      {#each assets as asset (asset.id)}
        <div class="list-item">
          <div class="title">
            <span>{asset.name}</span>
            {#if asset.shared_across_workspaces}<span class="badge">{t('assets.sharedBadge')}</span>{/if}
            <div class="meta">{asset.description}</div>
            <div class="meta mono">
              v{asset.latest_version ?? 1} · {asset.workspace_id} · {formatDate(asset.created_at)}
              {#if asset.tags.length > 0} · {asset.tags.join(', ')}{/if}
            </div>
          </div>
          <span class="badge badge-{asset.classification.toLowerCase()}">
            {classificationLabel(asset.classification)}
          </span>
          <button type="button" class="btn btn-sm" onclick={() => showVersions(asset)}>{t('tab.versions')}</button>
          <button type="button" class="btn btn-sm" disabled={busy} onclick={() => instantiate(asset, asset.name.toLowerCase().replace(/[^a-z0-9]+/g, '-'))}>
            {t('assets.asProject')}
          </button>
          <button type="button" class="btn btn-sm" onclick={() => { attachAssetID = asset.id; attachVersion = asset.latest_version || 1; }}>
            {t('action.attach')}
          </button>
        </div>
      {/each}
    </div>
  {/if}
</div>

<div class="card">
  <h2>{t('assets.attachTitle')}</h2>
  <form class="grid grid-3" onsubmit={attach}>
    <div class="field">
      <label for="attach-project">{t('label.project')}</label>
      <select id="attach-project" bind:value={attachProjectID}>
        {#each projects as p (p.id)}
          <option value={p.id}>{p.title || p.slug}</option>
        {/each}
      </select>
    </div>
    <div class="field">
      <label for="attach-asset">{t('label.asset')}</label>
      <select id="attach-asset" bind:value={attachAssetID}>
        <option value="">{t('assets.selectAsset')}</option>
        {#each assets as a (a.id)}
          <option value={a.id}>{a.name} (v{a.latest_version ?? 1})</option>
        {/each}
      </select>
    </div>
    <div class="field">
      <label for="attach-dir">{t('assets.targetDir')}</label>
      <input id="attach-dir" bind:value={attachTargetDir} placeholder="assets" />
    </div>
    <div class="field">
      <label for="attach-mode">{t('label.mode')}</label>
      <select id="attach-mode" bind:value={attachMode}>
        <option value="patch">patch</option>
        <option value="sync">sync</option>
      </select>
    </div>
    <div class="field">
      <label for="attach-version">{t('assets.versionLatest')}</label>
      <input id="attach-version" type="number" min="0" bind:value={attachVersion} />
    </div>
    <div style="display: flex; align-items: flex-end;">
      <button type="submit" class="btn-primary" disabled={busy || !attachAssetID || !attachProjectID}>
        {t('action.attach')}
      </button>
    </div>
  </form>
</div>

{#if versionAsset}
  <Modal title={t('assets.versionsTitle', { name: versionAsset.name })} onclose={() => (versionAsset = null)}>
    {#if versions.length === 0}
      <p class="muted">{t('assets.noVersions')}</p>
    {:else}
      <div class="list">
        {#each versions as ver (ver.id)}
          <div class="list-item">
            <div class="title">
              <span>{t('assets.versionN', { version: ver.version })}</span>
              <div class="meta">{formatDate(ver.created_at)} · {t('assets.filesCount', { count: ver.manifest.length })}</div>
            </div>
            <span class="badge">{formatBytes(ver.manifest.reduce((sum, f) => sum + f.size, 0))}</span>
          </div>
        {/each}
      </div>
    {/if}
    <form class="stack" onsubmit={addVersion} style="margin-top: 1rem;">
      <div class="field">
        <label for="version-files">{t('assets.filesForVersion')}</label>
        <input id="version-files" type="file" multiple bind:files={newVersionFiles} />
      </div>
      <button type="submit" class="btn-primary" disabled={busy || !newVersionFiles}>{t('assets.uploadVersion')}</button>
    </form>
    <div class="modal-actions">
      <button type="button" onclick={() => (versionAsset = null)}>{t('action.close')}</button>
    </div>
  </Modal>
{/if}

{#if showCreate}
  <Modal title={t('assets.newTitle')} onclose={() => (showCreate = false)}>
    <form class="stack" onsubmit={createAsset}>
      <div class="field">
        <label for="asset-name">{t('label.name')}</label>
        <input id="asset-name" bind:value={form.name} required />
      </div>
      <div class="field">
        <label for="asset-description">{t('label.description')}</label>
        <textarea id="asset-description" rows="2" bind:value={form.description}></textarea>
      </div>
      <div class="grid grid-2">
        <div class="field">
          <label for="asset-group">{t('label.group')}</label>
          <input id="asset-group" bind:value={form.group} />
        </div>
        <div class="field">
          <label for="asset-class">{t('label.classification')}</label>
          <select id="asset-class" bind:value={form.classification}>
            {#each CLASSIFICATIONS as c}
              <option value={c}>{classificationLabel(c)}</option>
            {/each}
          </select>
        </div>
      </div>
      <div class="field">
        <label for="asset-tags">{t('assets.tags')}</label>
        <input id="asset-tags" bind:value={form.tags} placeholder="layout, boilerplate" />
      </div>
      <label class="check">
        <input type="checkbox" bind:checked={form.shared} />
        {t('assets.shareAcross')}
      </label>
      <div class="field">
        <label for="asset-files">{t('assets.filesV1')}</label>
        <input id="asset-files" type="file" multiple bind:files={createFiles} />
      </div>
      <div class="modal-actions">
        <button type="button" onclick={() => (showCreate = false)}>{t('action.cancel')}</button>
        <button type="submit" class="btn-primary" disabled={busy}>{t('action.create')}</button>
      </div>
    </form>
  </Modal>
{/if}
