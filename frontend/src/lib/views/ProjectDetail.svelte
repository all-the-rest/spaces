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
  import { i18n } from '../i18n.svelte';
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

  const t = i18n.t;

  const tabs = [
    ['dateien', 'tab.files'],
    ['versionen', 'tab.versions'],
    ['veroeffentlichung', 'tab.publishing'],
    ['freigaben', 'tab.shares'],
    ['statistik', 'tab.stats'],
    ['einstellungen', 'tab.settings']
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
      notify(t('notify.settingsSaved'));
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
      notify(t('notify.projectMoved'));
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
      notify(t('notify.copyCreated', { slug: created.slug }));
      copySlug = '';
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function remove() {
    if (!project || !confirm(t('confirm.deleteProject', { slug: project.slug }))) return;
    busy = true;
    try {
      await api.deleteProject(projectID);
      notify(t('notify.projectDeleted'));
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
  <button type="button" class="btn btn-sm" onclick={onback}>{t('action.backProjects')}</button>
  <h1>{project?.title || project?.slug || t('project.fallbackTitle')}</h1>
  {#if project}
    <span class="badge badge-{project.classification.toLowerCase()}">{classificationLabel(project.classification)}</span>
    {#if project.publish_url}
      <a class="btn btn-sm" href={project.publish_url} target="_blank" rel="noopener noreferrer">{t('project.publishedExt')}</a>
    {/if}
  {/if}
</div>

{#if project}
  <p class="muted small">
    <span class="mono">{project.slug}</span> · {t('project.metaWorkspace', { id: project.workspace_id })} · {t('projects.metaRevision', { revision: project.current_revision })} ·
    {t('project.metaLastChange', { date: formatDate(project.last_change_at) })} · {profileLabel(project.security_profile)}
  </p>
{/if}

<div class="subnav" role="navigation" aria-label={t('project.subnavAria')}>
  {#each tabs as [key, label]}
    <button
      type="button"
      aria-current={tab === key ? 'page' : undefined}
      onclick={() => ontab(key)}
    >
      {t(label)}
    </button>
  {/each}
</div>

{#if tab === 'dateien'}
  <FilesPanel {projectID} {notify} onchanged={onchanged} />
{:else if tab === 'versionen'}
  <HistoryPanel {projectID} workspaceID={workspace?.id ?? project?.workspace_id ?? ''} {notify} onchanged={onchanged} />
{:else if tab === 'veroeffentlichung'}
  {#if project?.id === projectID}
    {#key projectID}
      <PublishPanel {projectID} defaultSlug={project.slug}
        confidential={(project.security_profile || workspace?.security_profile) === 'confidential'}
        {notify} {onchanged} />
    {/key}
  {/if}
{:else if tab === 'freigaben'}
  <SharesPanel {projectID} {workspace} {notify} onchanged={onchanged} />
{:else if tab === 'statistik'}
  {#if stats}
    <div class="grid grid-3">
      <div class="kpi"><div class="value">{formatBytes(stats.logical_bytes)}</div><div class="label">{t('project.kpiLogical')}</div></div>
      <div class="kpi"><div class="value">{formatBytes(stats.physical_bytes)}</div><div class="label">{t('project.kpiPhysical')}</div></div>
      <div class="kpi"><div class="value">{formatBytes(stats.saved_bytes)}</div><div class="label">{t('project.kpiSaved')}</div></div>
      <div class="kpi"><div class="value">{stats.unique_blobs}</div><div class="label">{t('project.kpiUnique')}</div></div>
      <div class="kpi"><div class="value">{formatBytes(stats.history_bytes)}</div><div class="label">{t('project.kpiHistory')}</div></div>
      <div class="kpi"><div class="value">{formatBytes(stats.reclaimable_bytes)}</div><div class="label">{t('project.kpiReclaimable')}</div></div>
    </div>
  {:else}
    <div class="empty">{t('stats.loading')}</div>
  {/if}
{:else if tab === 'einstellungen' && project}
  <div class="grid grid-2" style="align-items: start;">
    <div class="card">
      <h2>{t('project.metadata')}</h2>
      <form class="stack" onsubmit={saveSettings}>
        <div class="field">
          <label for="edit-title">{t('label.title')}</label>
          <input id="edit-title" bind:value={form.title} required />
        </div>
        <div class="field">
          <label for="edit-class">{t('label.classification')}</label>
          <select id="edit-class" bind:value={form.classification}>
            {#each CLASSIFICATIONS as c}
              <option value={c}>{classificationLabel(c)}</option>
            {/each}
          </select>
        </div>
        <div class="field">
          <label for="edit-profile">{t('label.securityProfile')}</label>
          <select id="edit-profile" bind:value={form.profile}>
            <option value="">{t('profile.default')}</option>
            {#each PROFILES as p}
              <option value={p}>{profileLabel(p)}</option>
            {/each}
          </select>
        </div>
        <button type="submit" class="btn-primary" disabled={busy}>{t('action.save')}</button>
      </form>
    </div>
    <div class="card">
      <h2>{t('project.moveCopy')}</h2>
      <div class="stack">
        <div class="field">
          <label for="target-ws">{t('project.targetWorkspace')}</label>
          <select id="target-ws" bind:value={targetWorkspace}>
            {#each workspaces as ws (ws.id)}
              <option value={ws.id}>{ws.name}</option>
            {/each}
          </select>
        </div>
        <button type="button" disabled={busy || targetWorkspace === project.workspace_id} onclick={move}>
          {t('project.move')}
        </button>
        <form class="row" onsubmit={copy}>
          <div class="field" style="flex: 1;">
            <label for="copy-slug">{t('project.copySlug')}</label>
            <input id="copy-slug" bind:value={copySlug} placeholder={t('project.copySlugPlaceholder')} required pattern="[a-z0-9][a-z0-9-]*" />
          </div>
          <button type="submit" disabled={busy}>{t('action.copy')}</button>
        </form>
        <hr style="border: 0; border-top: 1px solid var(--border); width: 100%;" />
        <button type="button" class="btn-danger" disabled={busy} onclick={remove}>{t('project.delete')}</button>
      </div>
    </div>
  </div>
{/if}
