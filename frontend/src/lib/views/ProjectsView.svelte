<script lang="ts">
  import { onMount } from 'svelte';
  import { api, type CreateProjectBody } from '../api';
  import {
    CLASSIFICATIONS,
    PROFILES,
    classificationLabel,
    errorMessage,
    formatDate,
    profileLabel
  } from '../format';
  import { i18n } from '../i18n.svelte';
  import Modal from '../components/Modal.svelte';
  import type { GroupInfo, LivePreview, Notify, PreviewShare, Project } from '../types';

  let {
    workspaceID,
    notify,
    onopen
  }: { workspaceID: string; notify: Notify; onopen: (projectID: string) => void } = $props();

  const t = i18n.t;

  let projects = $state<Project[]>([]);
  let groups = $state<GroupInfo[]>([]);
  let search = $state('');
  let groupFilter = $state('');
  let includeArchived = $state(false);
  let loading = $state(false);
  let showCreate = $state(false);
  let newGroup = $state('');
  let previewLink = $state<PreviewShare | null>(null);
  let livePreviewLink = $state<LivePreview | null>(null);
  let busyID = $state('');
  let form = $state({
    slug: '',
    title: '',
    classification: 'UNCLASSIFIED',
    profile: '',
    group_id: ''
  });

  const visibleProjects = $derived(
    projects.filter((p) => (includeArchived ? true : !p.archived))
  );

  async function load() {
    loading = true;
    try {
      const [pr, gr] = await Promise.all([
        api.projects(workspaceID, search.trim()),
        api.groups(workspaceID)
      ]);
      projects = pr;
      groups = gr;
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    void load();
  });

  $effect(() => {
    void workspaceID;
    void search;
    const handle = setTimeout(() => {
      if (workspaceID) void load();
    }, 180);
    return () => clearTimeout(handle);
  });

  async function createProject(event: SubmitEvent) {
    event.preventDefault();
    const body: CreateProjectBody = {
      workspace_id: workspaceID,
      slug: form.slug.trim(),
      title: form.title.trim(),
      classification: form.classification,
      profile: form.profile,
      group_id: groupFilter || form.group_id
    };
    try {
      const created = await api.createProject(body);
      showCreate = false;
      form = { slug: '', title: '', classification: 'UNCLASSIFIED', profile: '', group_id: '' };
      notify(t('notify.projectCreated', { title: created.title }));
      await load();
      onopen(created.id);
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  async function createGroup(event: SubmitEvent) {
    event.preventDefault();
    if (!newGroup.trim()) return;
    try {
      await api.createGroup(workspaceID, newGroup.trim());
      newGroup = '';
      notify(t('notify.groupCreated'));
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  async function toggleArchive(project: Project) {
    busyID = project.id;
    try {
      await api.archiveProject(project.id, !project.archived);
      notify(project.archived ? t('notify.projectRestored') : t('notify.projectArchived'));
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busyID = '';
    }
  }

  async function createPreview(project: Project) {
    busyID = project.id;
    try {
      const sh = await api.preview(project.id);
      previewLink = sh;
      notify(t('notify.previewCreated'));
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busyID = '';
    }
  }

  async function createLivePreview(project: Project) {
    busyID = project.id;
    try {
      livePreviewLink = await api.livePreview(project.id);
      notify(t('notify.livePreviewCreated'));
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busyID = '';
    }
  }

  async function revokeLivePreview() {
    if (!livePreviewLink) return;
    const requested = livePreviewLink;
    busyID = requested.project_id;
    try {
      await api.revokeLivePreview(requested.id);
      if (livePreviewLink?.id === requested.id) livePreviewLink = null;
      notify(t('notify.livePreviewRevoked'));
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busyID = '';
    }
  }

  const filtered = $derived(
    groupFilter ? visibleProjects.filter((p) => p.group_id === groupFilter) : visibleProjects
  );
</script>

<div class="page-head">
  <h1>{t('nav.projects')}</h1>
  <button type="button" class="btn-primary" onclick={() => (showCreate = true)}>{t('projects.new')}</button>
</div>

<div class="card">
  <div class="row">
    <div class="field" style="flex: 2; min-width: 12rem;">
      <label for="project-search">{t('label.search')}</label>
      <input
        id="project-search"
        type="search"
        placeholder={t('projects.searchPlaceholder')}
        bind:value={search}
      />
    </div>
    <div class="field" style="flex: 1; min-width: 10rem;">
      <label for="group-filter">{t('label.group')}</label>
      <select id="group-filter" bind:value={groupFilter}>
        <option value="">{t('projects.allGroups')}</option>
        {#each groups as group (group.id)}
          <option value={group.id}>{group.name}</option>
        {/each}
      </select>
    </div>
    <label class="check">
      <input type="checkbox" bind:checked={includeArchived} />
      {t('projects.showArchived')}
    </label>
  </div>
</div>

{#if previewLink}
  <div class="notice">
    <div class="notice-row">
      <span>{t('projects.preview')}<a href={previewLink.url} target="_blank" rel="noopener noreferrer" class="mono">{previewLink.url}</a>
        <span class="muted small"> {t('projects.validUntil', { date: formatDate(previewLink.expires_at) })}</span></span>
      <button type="button" class="btn-sm" onclick={() => (previewLink = null)}>{t('action.close')}</button>
    </div>
  </div>
{/if}

{#if livePreviewLink?.url}
  <div class="notice">
    <div class="notice-row">
      <span>{t('projects.livePreview')}<a href={livePreviewLink.url} target="_blank" rel="noopener noreferrer" class="mono">{livePreviewLink.url}</a>
        {#if livePreviewLink.expires_at}<span class="muted small"> {t('projects.validUntil', { date: formatDate(livePreviewLink.expires_at) })}</span>{/if}</span>
      <button type="button" class="btn-sm" onclick={revokeLivePreview}>{t('action.revoke')}</button>
    </div>
  </div>
{/if}

<div class="card">
  {#if loading && projects.length === 0}
    <p class="muted">{t('projects.loading')}</p>
  {:else if filtered.length === 0}
    <div class="empty">{t('projects.empty')}</div>
  {:else}
    <div class="list">
      {#each filtered as project (project.id)}
        <div class="list-item">
          <div class="title">
            <button type="button" class="btn-link" onclick={() => onopen(project.id)}>{project.title || project.slug}</button>
            {#if project.archived}<span class="badge">{t('status.archived')}</span>{/if}
            <div class="meta mono">{project.slug} · {t('projects.metaRevision', { revision: project.current_revision })} · {formatDate(project.last_change_at)}</div>
          </div>
          <span class="badge badge-{project.classification.toLowerCase()}">
            {classificationLabel(project.classification)}
          </span>
          <span class="badge">{profileLabel(project.security_profile)}</span>
          <div class="row">
            {#if project.publish_url}
              <a class="btn btn-sm" href={project.publish_url} target="_blank" rel="noopener noreferrer">{t('project.publishedExt')}</a>
            {/if}
            <button type="button" class="btn btn-sm" disabled={busyID === project.id} onclick={() => createPreview(project)}>
              {t('action.preview')}
            </button>
            <button type="button" class="btn btn-sm" disabled={busyID === project.id} onclick={() => createLivePreview(project)}>
              {t('action.livePreview')}
            </button>
            <button type="button" class="btn btn-sm" disabled={busyID === project.id} onclick={() => toggleArchive(project)}>
              {project.archived ? t('action.activate') : t('action.archive')}
            </button>
            <button type="button" class="btn btn-sm" onclick={() => onopen(project.id)}>{t('action.open')}</button>
          </div>
        </div>
      {/each}
    </div>
  {/if}
</div>

<div class="card">
  <h3>{t('projects.groups')}</h3>
  {#if groups.length === 0}
    <p class="muted small">{t('projects.noGroups')}</p>
  {:else}
    <div class="row">
      {#each groups as group (group.id)}
        <button
          type="button"
          class="btn btn-sm"
          aria-pressed={groupFilter === group.id}
          onclick={() => (groupFilter = groupFilter === group.id ? '' : group.id)}
        >
          {group.name}
        </button>
      {/each}
    </div>
  {/if}
  <form class="row" onsubmit={createGroup} style="margin-top: 0.85rem;">
    <div class="field" style="flex: 1;">
      <label for="new-group">{t('projects.newGroup')}</label>
      <input id="new-group" bind:value={newGroup} placeholder={t('projects.groupNamePlaceholder')} required />
    </div>
    <button type="submit" class="btn">{t('projects.createGroup')}</button>
  </form>
</div>

{#if showCreate}
  <Modal title={t('projects.createTitle')} onclose={() => (showCreate = false)}>
    <form class="stack" onsubmit={createProject}>
      <div class="field">
        <label for="new-slug">{t('label.slug')}</label>
        <input id="new-slug" bind:value={form.slug} placeholder={t('projects.slugPlaceholder')} required pattern="[a-z0-9][a-z0-9-]*" />
      </div>
      <div class="field">
        <label for="new-title">{t('label.title')}</label>
        <input id="new-title" bind:value={form.title} placeholder={t('projects.titlePlaceholder')} required />
      </div>
      <div class="grid grid-2">
        <div class="field">
          <label for="new-class">{t('label.classification')}</label>
          <select id="new-class" bind:value={form.classification}>
            {#each CLASSIFICATIONS as c}
              <option value={c}>{classificationLabel(c)}</option>
            {/each}
          </select>
        </div>
        <div class="field">
          <label for="new-profile">{t('label.securityProfile')}</label>
          <select id="new-profile" bind:value={form.profile}>
            <option value="">{t('profile.default')}</option>
            {#each PROFILES as p}
              <option value={p}>{profileLabel(p)}</option>
            {/each}
          </select>
        </div>
      </div>
      <div class="field">
        <label for="new-group-id">{t('label.group')}</label>
        <select id="new-group-id" bind:value={form.group_id}>
          <option value="">{t('projects.noGroup')}</option>
          {#each groups as group (group.id)}
            <option value={group.id}>{group.name}</option>
          {/each}
        </select>
      </div>
      <div class="modal-actions">
        <button type="button" onclick={() => (showCreate = false)}>{t('action.cancel')}</button>
        <button type="submit" class="btn-primary">{t('action.create')}</button>
      </div>
    </form>
  </Modal>
{/if}
