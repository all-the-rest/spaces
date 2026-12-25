<script lang="ts">
  import { api, asArray } from '../api';
  import { errorMessage, formatBytes } from '../format';
  import { i18n } from '../i18n.svelte';
  import type { Notify, Project, StorageStats } from '../types';

  let {
    projects,
    notify,
    onchanged
  }: { projects: Project[]; notify: Notify; onchanged: () => void } = $props();

  const t = i18n.t;

  let stats = $state<StorageStats | null>(null);
  let busy = $state(false);

  async function load() {
    try {
      stats = await api.stats();
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  $effect(() => {
    void load();
  });

  async function gc() {
    if (!confirm(t('confirm.gc'))) return;
    busy = true;
    try {
      const res = await api.gc();
      notify(t('notify.gc', { count: res.removed, bytes: formatBytes(res.freed_bytes) }));
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  const projectRows = $derived(
    asArray(projects).map((p) => ({
      project: p,
      logical: stats?.per_project_bytes[p.id] ?? 0,
      history: stats?.history_per_project_bytes[p.id] ?? 0
    }))
  );
</script>

<div class="page-head">
  <h1>{t('stats.title')}</h1>
  <button type="button" class="btn" disabled={busy} onclick={gc}>{t('stats.gc')}</button>
</div>

{#if stats}
  <div class="grid grid-3" style="margin-bottom: 1rem;">
    <div class="kpi"><div class="value">{formatBytes(stats.logical_bytes)}</div><div class="label">{t('stats.logicalBytes')}</div></div>
    <div class="kpi"><div class="value">{formatBytes(stats.physical_bytes)}</div><div class="label">{t('stats.physicalBytes')}</div></div>
    <div class="kpi"><div class="value">{formatBytes(stats.saved_bytes)}</div><div class="label">{t('stats.dedup')}</div></div>
    <div class="kpi"><div class="value">{stats.unique_blobs}</div><div class="label">{t('stats.uniqueBlobs')}</div></div>
    <div class="kpi"><div class="value">{formatBytes(stats.history_bytes)}</div><div class="label">{t('stats.history')}</div></div>
    <div class="kpi"><div class="value">{formatBytes(stats.reclaimable_bytes)}</div><div class="label">{t('stats.reclaimable')}</div></div>
  </div>

  <div class="card">
    <h2>{t('stats.perProject')}</h2>
    {#if projectRows.length === 0}
      <p class="muted small">{t('stats.noProjects')}</p>
    {:else}
      <div class="table-wrap">
        <table>
          <thead>
            <tr><th>{t('table.project')}</th><th>{t('table.current')}</th><th>{t('project.kpiHistory')}</th></tr>
          </thead>
          <tbody>
            {#each projectRows as row (row.project.id)}
              <tr>
                <td><span class="mono">{row.project.slug}</span> <span class="muted small">({row.project.workspace_id})</span></td>
                <td>{formatBytes(row.logical)}</td>
                <td>{formatBytes(row.history)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </div>
{:else}
  <div class="empty">{t('stats.loading')}</div>
{/if}
