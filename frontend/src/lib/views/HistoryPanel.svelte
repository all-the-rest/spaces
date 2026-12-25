<script lang="ts">
  import { api } from '../api';
  import { parseDiffLines } from '../diff';
  import { errorMessage, formatBytes, formatDate } from '../format';
  import { i18n } from '../i18n.svelte';
  import type { Notify, Snapshot, SnapshotDiff } from '../types';

  let {
    projectID,
    workspaceID,
    notify,
    onchanged
  }: { projectID: string; workspaceID: string; notify: Notify; onchanged: () => void } = $props();

  const t = i18n.t;

  let snapshots = $state<Snapshot[]>([]);
  let loading = $state(false);
  let fromID = $state('');
  let toID = $state('');
  let diff = $state<SnapshotDiff | null>(null);
  let description = $state('');
  let busy = $state(false);
  let forkSlug = $state('');
  let showFork = $state(false);

  const diffLines = $derived(diff ? parseDiffLines(diff.diff) : []);

  async function load() {
    const requested = projectID;
    loading = true;
    try {
      const loaded = await api.snapshots(requested);
      if (requested !== projectID) return;
      snapshots = loaded;
      if (snapshots.length > 0) {
        if (!snapshots.some((s) => s.id === toID)) toID = snapshots[0].id;
        if (!snapshots.some((s) => s.id === fromID)) {
          fromID = snapshots.length > 1 ? snapshots[1].id : snapshots[0].id;
        }
      }
      if (fromID && toID && fromID !== toID) await compare();
      else diff = null;
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void projectID;
    snapshots = [];
    fromID = '';
    toID = '';
    diff = null;
    void load();
  });

  async function compare() {
    if (!fromID || !toID) return;
    const requested = projectID;
    try {
      const result = await api.diff(requested, fromID, toID);
      if (requested !== projectID) return;
      diff = result;
    } catch (err) {
      diff = null;
      notify(errorMessage(err), 'error');
    }
  }

  async function createSnapshot(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    try {
      const res = await api.createSnapshot(projectID, { description: description.trim() });
      notify(res.created ? t('notify.snapshotCreated') : t('notify.snapshotUnchanged'));
      description = '';
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function restore(snapshotID: string) {
    if (!confirm(t('confirm.restore'))) return;
    busy = true;
    try {
      const res = await api.restoreSnapshot(snapshotID);
      notify(t('notify.restored', { revision: res.revision }));
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function restoreFile(snapshotID: string, path: string) {
    busy = true;
    try {
      const res = await api.restoreFile(snapshotID, path);
      notify(t('notify.fileRestored', { path, revision: res.revision }));
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function fork(event: SubmitEvent) {
    event.preventDefault();
    if (!fromID) return;
    busy = true;
    try {
      const created = await api.forkSnapshot(fromID, workspaceID, forkSlug.trim());
      notify(t('notify.forked', { title: created.title || created.slug }));
      showFork = false;
      forkSlug = '';
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }
</script>

<div class="grid grid-2" style="align-items: start;">
  <div class="card">
    <div class="card-head">
      <h2>{t('history.title')}</h2>
      {#if snapshots.length > 0}
        <button type="button" class="btn btn-sm" onclick={() => (showFork = !showFork)}>Fork</button>
      {/if}
    </div>
    <form class="stack" onsubmit={createSnapshot} style="margin-bottom: 1rem;">
      <div class="field">
        <label for="snap-desc">{t('history.manualSnapshot')}</label>
        <input id="snap-desc" bind:value={description} placeholder={t('history.snapshotPlaceholder')} />
      </div>
      <div class="row">
        <button type="submit" class="btn-primary btn-sm" disabled={busy}>{t('history.createSnapshot')}</button>
      </div>
    </form>

    {#if showFork}
      <form class="row" onsubmit={fork} style="margin-bottom: 1rem;">
        <div class="field" style="flex: 1;">
          <label for="fork-slug">{t('history.newSlug')}</label>
          <input id="fork-slug" bind:value={forkSlug} required pattern="[a-z0-9][a-z0-9-]*" />
        </div>
        <button type="submit" class="btn btn-sm" disabled={busy || !fromID}>{t('history.createFork')}</button>
      </form>
    {/if}

    {#if loading && snapshots.length === 0}
      <p class="muted">{t('history.loading')}</p>
    {:else if snapshots.length === 0}
      <div class="empty">{t('history.empty')}</div>
    {:else}
      <div class="list">
        {#each snapshots as snap (snap.id)}
          <div class="list-item">
            <div class="title">
              <span>{snap.description || snap.trigger}</span>
              {#if snap.protected}<span class="badge badge-green">{t('status.protected')}</span>{/if}
              <div class="meta mono">{snap.id} · {t('assets.filesCount', { count: snap.manifest.length })} · {formatDate(snap.created_at)}</div>
              <div class="meta">{snap.author || t('label.system')} · {t('history.trigger', { trigger: snap.trigger })}</div>
            </div>
            <button type="button" class="btn btn-sm btn-danger" disabled={busy} onclick={() => restore(snap.id)}>
              {t('action.restore')}
            </button>
          </div>
        {/each}
      </div>
    {/if}
  </div>

  <div class="card">
    <div class="card-head">
      <h2>{t('history.diff')}</h2>
      <button type="button" class="btn btn-sm" disabled={!fromID || !toID} onclick={compare}>{t('action.compare')}</button>
    </div>
    <div class="grid grid-2" style="margin-bottom: 0.85rem;">
      <div class="field">
        <label for="diff-from">{t('history.from')}</label>
        <select id="diff-from" bind:value={fromID} onchange={compare}>
          {#each snapshots as snap (snap.id)}
            <option value={snap.id}>{formatDate(snap.created_at)} · {snap.description || snap.trigger}</option>
          {/each}
        </select>
      </div>
      <div class="field">
        <label for="diff-to">{t('history.to')}</label>
        <select id="diff-to" bind:value={toID} onchange={compare}>
          {#each snapshots as snap (snap.id)}
            <option value={snap.id}>{formatDate(snap.created_at)} · {snap.description || snap.trigger}</option>
          {/each}
        </select>
      </div>
    </div>

    {#if !diff}
      <p class="muted small">{t('history.selectTwo')}</p>
    {:else if diff.changes.length === 0}
      <p class="muted small">{t('history.noChanges')}</p>
    {:else}
      <div class="table-wrap" style="margin-bottom: 0.85rem;">
        <table>
          <thead>
            <tr><th>{t('table.file')}</th><th>{t('table.change')}</th><th>{t('table.size')}</th><th></th></tr>
          </thead>
          <tbody>
            {#each diff.changes as change (change.path)}
              <tr>
                <td class="mono">{change.path}</td>
                <td><span class="badge">{change.operation}</span></td>
                <td class="small">{formatBytes(change.before_size)} → {formatBytes(change.after_size)}</td>
                <td>
                  <button
                    type="button"
                    class="btn btn-sm"
                    disabled={busy}
                    onclick={() => restoreFile(fromID, change.path)}
                  >
                    {t('history.restoreFrom')}
                  </button>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
      <div class="diff" aria-label={t('history.diffAria')}>
        {#each diffLines as line}
          <span class="diff-line diff-{line.kind}">{line.text || ' '}</span>
        {/each}
      </div>
    {/if}
  </div>
</div>
