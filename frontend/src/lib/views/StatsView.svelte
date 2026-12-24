<script lang="ts">
  import { api, asArray } from '../api';
  import { errorMessage, formatBytes } from '../format';
  import type { Notify, Project, StorageStats } from '../types';

  let {
    projects,
    notify,
    onchanged
  }: { projects: Project[]; notify: Notify; onchanged: () => void } = $props();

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
    if (!confirm('Nicht referenzierte Blobs endgültig entfernen?')) return;
    busy = true;
    try {
      const res = await api.gc();
      notify(`${res.removed} Blobs entfernt, ${formatBytes(res.freed_bytes)} freigegeben.`);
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
  <h1>Speicherstatistik</h1>
  <button type="button" class="btn" disabled={busy} onclick={gc}>Garbage Collection</button>
</div>

{#if stats}
  <div class="grid grid-3" style="margin-bottom: 1rem;">
    <div class="kpi"><div class="value">{formatBytes(stats.logical_bytes)}</div><div class="label">Logische Bytes</div></div>
    <div class="kpi"><div class="value">{formatBytes(stats.physical_bytes)}</div><div class="label">Physische Bytes</div></div>
    <div class="kpi"><div class="value">{formatBytes(stats.saved_bytes)}</div><div class="label">Deduplizierung</div></div>
    <div class="kpi"><div class="value">{stats.unique_blobs}</div><div class="label">Eindeutige Blobs</div></div>
    <div class="kpi"><div class="value">{formatBytes(stats.history_bytes)}</div><div class="label">Snapshot-Verlauf</div></div>
    <div class="kpi"><div class="value">{formatBytes(stats.reclaimable_bytes)}</div><div class="label">Freigebbar</div></div>
  </div>

  <div class="card">
    <h2>Pro Projekt</h2>
    {#if projectRows.length === 0}
      <p class="muted small">Keine Projekte sichtbar.</p>
    {:else}
      <div class="table-wrap">
        <table>
          <thead>
            <tr><th>Projekt</th><th>Arbeitsstand</th><th>Verlauf</th></tr>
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
  <div class="empty">Lade Statistik…</div>
{/if}
