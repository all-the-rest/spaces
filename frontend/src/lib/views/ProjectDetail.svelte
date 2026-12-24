<script lang="ts">
  import { api } from '../api';
  import {
    CLASSIFICATIONS,
    PROFILES,
    classificationLabel,
    errorMessage,
    formatBytes,
    formatDate,
    profileLabel
  } from '../format';
  import type { Notify, Project, StorageStats, Workspace } from '../types';
  import FilesPanel from './FilesPanel.svelte';
  import HistoryPanel from './HistoryPanel.svelte';
  import PublishPanel from './PublishPanel.svelte';
  import SharesPanel from './SharesPanel.svelte';

  let {
    projectID,
    tab = 'dateien',
    workspace,
    workspaces,
    notify,
    ontab,
    onback,
    onchanged
  }: {
    projectID: string;
    tab?: string;
    workspace: Workspace | undefined;
    workspaces: Workspace[];
    notify: Notify;
    ontab: (tab: string) => void;
    onback: () => void;
    onchanged: () => void;
  } = $props();

  const tabs = [
    ['dateien', 'Dateien'],
    ['versionen', 'Versionen'],
    ['veroeffentlichung', 'Veröffentlichung'],
    ['freigaben', 'Freigaben'],
    ['statistik', 'Statistik'],
    ['einstellungen', 'Einstellungen']
  ] as const;

  let project = $state<Project | null>(null);
  let stats = $state<StorageStats | null>(null);
  let busy = $state(false);
  let form = $state({ title: '', classification: '', profile: '', group_id: '' });
  let targetWorkspace = $state('');
  let copySlug = $state('');

  async function load() {
    const requested = projectID;
    try {
      const loaded = await api.project(requested);
      if (requested !== projectID) return;
      project = loaded;
      form = {
        title: project.title,
        classification: project.classification,
        profile: project.security_profile,
        group_id: project.group_id ?? ''
      };
      targetWorkspace = project.workspace_id;
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  async function loadStats() {
    const requested = projectID;
    try {
      const loaded = await api.projectStats(requested);
      if (requested !== projectID) return;
      stats = loaded;
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  $effect(() => {
    void projectID;
    project = null;
    stats = null;
    void load();
  });

  $effect(() => {
    if (tab === 'statistik' && projectID) void loadStats();
  });

  async function saveSettings(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    try {
      project = await api.updateProject(projectID, {
        title: form.title.trim(),
        classification: form.classification,
        profile: form.profile,
        group_id: form.group_id
      });
      notify('Projekteinstellungen gespeichert.');
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function move() {
    if (!targetWorkspace || targetWorkspace === project?.workspace_id) return;
    busy = true;
    try {
      project = await api.moveProject(projectID, targetWorkspace);
      notify('Projekt verschoben.');
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function copy(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    try {
      const created = await api.copyProject(projectID, targetWorkspace, copySlug.trim());
      notify(`Kopie „${created.slug}“ erstellt.`);
      copySlug = '';
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function remove() {
    if (!project || !confirm(`Projekt „${project.slug}“ endgültig löschen?`)) return;
    busy = true;
    try {
      await api.deleteProject(projectID);
      notify('Projekt gelöscht.');
      onchanged();
      onback();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }
</script>

<div class="page-head">
  <button type="button" class="btn btn-sm" onclick={onback}>← Projekte</button>
  <h1>{project?.title || project?.slug || 'Projekt'}</h1>
  {#if project}
    <span class="badge badge-{project.classification.toLowerCase()}">{classificationLabel(project.classification)}</span>
    {#if project.publish_url}
      <a class="btn btn-sm" href={project.publish_url} target="_blank" rel="noopener noreferrer">Veröffentlicht ↗</a>
    {/if}
  {/if}
</div>

{#if project}
  <p class="muted small">
    <span class="mono">{project.slug}</span> · Workspace {project.workspace_id} · Revision {project.current_revision} ·
    Letzte Änderung {formatDate(project.last_change_at)} · {profileLabel(project.security_profile)}
  </p>
{/if}

<div class="subnav" role="navigation" aria-label="Projektbereiche">
  {#each tabs as [key, label]}
    <button
      type="button"
      aria-current={tab === key ? 'page' : undefined}
      onclick={() => ontab(key)}
    >
      {label}
    </button>
  {/each}
</div>

{#if tab === 'dateien'}
  <FilesPanel {projectID} {notify} onchanged={onchanged} />
{:else if tab === 'versionen'}
  <HistoryPanel {projectID} workspaceID={workspace?.id ?? project?.workspace_id ?? ''} {notify} onchanged={onchanged} />
{:else if tab === 'veroeffentlichung'}
  <PublishPanel {projectID} {notify} onchanged={onchanged} />
{:else if tab === 'freigaben'}
  <SharesPanel {projectID} {workspace} {notify} onchanged={onchanged} />
{:else if tab === 'statistik'}
  {#if stats}
    <div class="grid grid-3">
      <div class="kpi"><div class="value">{formatBytes(stats.logical_bytes)}</div><div class="label">Logisch (Dateien)</div></div>
      <div class="kpi"><div class="value">{formatBytes(stats.physical_bytes)}</div><div class="label">Physisch (Blobs)</div></div>
      <div class="kpi"><div class="value">{formatBytes(stats.saved_bytes)}</div><div class="label">Dedupliziert gespart</div></div>
      <div class="kpi"><div class="value">{stats.unique_blobs}</div><div class="label">Eindeutige Blobs</div></div>
      <div class="kpi"><div class="value">{formatBytes(stats.history_bytes)}</div><div class="label">Verlauf</div></div>
      <div class="kpi"><div class="value">{formatBytes(stats.reclaimable_bytes)}</div><div class="label">Freigebbar (GC)</div></div>
    </div>
  {:else}
    <div class="empty">Lade Statistik…</div>
  {/if}
{:else if tab === 'einstellungen' && project}
  <div class="grid grid-2" style="align-items: start;">
    <div class="card">
      <h2>Metadaten</h2>
      <form class="stack" onsubmit={saveSettings}>
        <div class="field">
          <label for="edit-title">Titel</label>
          <input id="edit-title" bind:value={form.title} required />
        </div>
        <div class="field">
          <label for="edit-class">Klassifizierung</label>
          <select id="edit-class" bind:value={form.classification}>
            {#each CLASSIFICATIONS as c}
              <option value={c}>{classificationLabel(c)}</option>
            {/each}
          </select>
        </div>
        <div class="field">
          <label for="edit-profile">Sicherheitsprofil</label>
          <select id="edit-profile" bind:value={form.profile}>
            <option value="">Standard</option>
            {#each PROFILES as p}
              <option value={p}>{profileLabel(p)}</option>
            {/each}
          </select>
        </div>
        <button type="submit" class="btn-primary" disabled={busy}>Speichern</button>
      </form>
    </div>
    <div class="card">
      <h2>Verschieben / Kopieren</h2>
      <div class="stack">
        <div class="field">
          <label for="target-ws">Ziel-Workspace</label>
          <select id="target-ws" bind:value={targetWorkspace}>
            {#each workspaces as ws (ws.id)}
              <option value={ws.id}>{ws.name}</option>
            {/each}
          </select>
        </div>
        <button type="button" disabled={busy || targetWorkspace === project.workspace_id} onclick={move}>
          Projekt verschieben
        </button>
        <form class="row" onsubmit={copy}>
          <div class="field" style="flex: 1;">
            <label for="copy-slug">Slug der Kopie</label>
            <input id="copy-slug" bind:value={copySlug} placeholder="neue-seite" required pattern="[a-z0-9][a-z0-9-]*" />
          </div>
          <button type="submit" disabled={busy}>Kopieren</button>
        </form>
        <hr style="border: 0; border-top: 1px solid var(--border); width: 100%;" />
        <button type="button" class="btn-danger" disabled={busy} onclick={remove}>Projekt löschen</button>
      </div>
    </div>
  </div>
{/if}
