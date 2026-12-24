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
  import Modal from '../components/Modal.svelte';
  import type { GroupInfo, Notify, PreviewShare, Project } from '../types';

  let {
    workspaceID,
    notify,
    onopen
  }: { workspaceID: string; notify: Notify; onopen: (projectID: string) => void } = $props();

  let projects = $state<Project[]>([]);
  let groups = $state<GroupInfo[]>([]);
  let search = $state('');
  let groupFilter = $state('');
  let includeArchived = $state(false);
  let loading = $state(false);
  let showCreate = $state(false);
  let newGroup = $state('');
  let previewLink = $state<PreviewShare | null>(null);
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
      notify(`Projekt „${created.title}“ angelegt.`);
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
      notify('Gruppe angelegt.');
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  async function toggleArchive(project: Project) {
    busyID = project.id;
    try {
      await api.archiveProject(project.id, !project.archived);
      notify(project.archived ? 'Projekt wiederhergestellt.' : 'Projekt archiviert.');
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
      notify('Vorschau-Link erstellt (zeitlich begrenzt).');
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
  <h1>Projekte</h1>
  <button type="button" class="btn-primary" onclick={() => (showCreate = true)}>+ Neues Projekt</button>
</div>

<div class="card">
  <div class="row">
    <div class="field" style="flex: 2; min-width: 12rem;">
      <label for="project-search">Suche</label>
      <input
        id="project-search"
        type="search"
        placeholder="Titel oder Slug…"
        bind:value={search}
      />
    </div>
    <div class="field" style="flex: 1; min-width: 10rem;">
      <label for="group-filter">Gruppe</label>
      <select id="group-filter" bind:value={groupFilter}>
        <option value="">Alle Gruppen</option>
        {#each groups as group (group.id)}
          <option value={group.id}>{group.name}</option>
        {/each}
      </select>
    </div>
    <label class="check">
      <input type="checkbox" bind:checked={includeArchived} />
      Archivierte anzeigen
    </label>
  </div>
</div>

{#if previewLink}
  <div class="notice">
    <div class="notice-row">
      <span>Vorschau: <a href={previewLink.url} target="_blank" rel="noopener noreferrer" class="mono">{previewLink.url}</a>
        <span class="muted small"> (gültig bis {formatDate(previewLink.expires_at)})</span></span>
      <button type="button" class="btn-sm" onclick={() => (previewLink = null)}>Schließen</button>
    </div>
  </div>
{/if}

<div class="card">
  {#if loading && projects.length === 0}
    <p class="muted">Lade Projekte…</p>
  {:else if filtered.length === 0}
    <div class="empty">Keine Projekte gefunden.</div>
  {:else}
    <div class="list">
      {#each filtered as project (project.id)}
        <div class="list-item">
          <div class="title">
            <button type="button" class="btn-link" onclick={() => onopen(project.id)}>{project.title || project.slug}</button>
            {#if project.archived}<span class="badge">Archiviert</span>{/if}
            <div class="meta mono">{project.slug} · Revision {project.current_revision} · {formatDate(project.last_change_at)}</div>
          </div>
          <span class="badge badge-{project.classification.toLowerCase()}">
            {classificationLabel(project.classification)}
          </span>
          <span class="badge">{profileLabel(project.security_profile)}</span>
          <div class="row">
            {#if project.publish_url}
              <a class="btn btn-sm" href={project.publish_url} target="_blank" rel="noopener noreferrer">Veröffentlicht ↗</a>
            {/if}
            <button type="button" class="btn btn-sm" disabled={busyID === project.id} onclick={() => createPreview(project)}>
              Vorschau
            </button>
            <button type="button" class="btn btn-sm" disabled={busyID === project.id} onclick={() => toggleArchive(project)}>
              {project.archived ? 'Aktivieren' : 'Archivieren'}
            </button>
            <button type="button" class="btn btn-sm" onclick={() => onopen(project.id)}>Öffnen</button>
          </div>
        </div>
      {/each}
    </div>
  {/if}
</div>

<div class="card">
  <h3>Projektgruppen</h3>
  {#if groups.length === 0}
    <p class="muted small">Noch keine Gruppen angelegt.</p>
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
      <label for="new-group">Neue Gruppe</label>
      <input id="new-group" bind:value={newGroup} placeholder="Gruppenname" required />
    </div>
    <button type="submit" class="btn">Gruppe anlegen</button>
  </form>
</div>

{#if showCreate}
  <Modal title="Neues Projekt" onclose={() => (showCreate = false)}>
    <form class="stack" onsubmit={createProject}>
      <div class="field">
        <label for="new-slug">Slug</label>
        <input id="new-slug" bind:value={form.slug} placeholder="meine-seite" required pattern="[a-z0-9][a-z0-9-]*" />
      </div>
      <div class="field">
        <label for="new-title">Titel</label>
        <input id="new-title" bind:value={form.title} placeholder="Meine Seite" required />
      </div>
      <div class="grid grid-2">
        <div class="field">
          <label for="new-class">Klassifizierung</label>
          <select id="new-class" bind:value={form.classification}>
            {#each CLASSIFICATIONS as c}
              <option value={c}>{classificationLabel(c)}</option>
            {/each}
          </select>
        </div>
        <div class="field">
          <label for="new-profile">Sicherheitsprofil</label>
          <select id="new-profile" bind:value={form.profile}>
            <option value="">Standard</option>
            {#each PROFILES as p}
              <option value={p}>{profileLabel(p)}</option>
            {/each}
          </select>
        </div>
      </div>
      <div class="field">
        <label for="new-group-id">Gruppe</label>
        <select id="new-group-id" bind:value={form.group_id}>
          <option value="">Keine Gruppe</option>
          {#each groups as group (group.id)}
            <option value={group.id}>{group.name}</option>
          {/each}
        </select>
      </div>
      <div class="modal-actions">
        <button type="button" onclick={() => (showCreate = false)}>Abbrechen</button>
        <button type="submit" class="btn-primary">Erstellen</button>
      </div>
    </form>
  </Modal>
{/if}
