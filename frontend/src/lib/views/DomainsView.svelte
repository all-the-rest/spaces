<script lang="ts">
  import { asArray } from '../api';
  import { classificationLabel, profileLabel } from '../format';
  import type { Project, Workspace } from '../types';

  let {
    workspaces,
    workspace,
    projects
  }: { workspaces: Workspace[]; workspace: Workspace | undefined; projects: Project[] } = $props();

  const workspaceList = $derived(asArray(workspaces));
  const projectList = $derived(asArray(projects));
  const publishedProjects = $derived(projectList.filter((p) => p.publish_url));

  const policyLabel = (value: string): string =>
    ({ permissive: 'Freigegeben', confirm: 'Bestätigung erforderlich', restrictive: 'Eingeschränkt' })[value] ?? value;
</script>

<div class="page-head">
  <h1>Domain-Konfiguration</h1>
</div>

<p class="muted small">
  Die Hostnames werden serverseitig konfiguriert. Diese Ansicht zeigt die aktive Zuordnung
  und die veröffentlichten URLs — Management, Veröffentlichung und Freigaben laufen auf getrennten Origins.
</p>

{#if workspace}
  <div class="card">
    <div class="card-head">
      <h2>{workspace.name}</h2>
      <span class="badge badge-green">{workspace.id}</span>
    </div>
    <div class="table-wrap">
      <table>
        <tbody>
          <tr><th>Basis-Domain</th><td class="mono">{workspace.base_domain}</td></tr>
          <tr><th>Publish-Host</th><td class="mono">{workspace.publish_host}</td></tr>
          <tr><th>Share-Host</th><td class="mono">{workspace.share_host}</td></tr>
          <tr><th>Klassifizierungsrichtlinie</th><td>{policyLabel(workspace.classification_policy)}</td></tr>
          <tr><th>Sicherheitsprofil</th><td>{profileLabel(workspace.security_profile)}</td></tr>
        </tbody>
      </table>
    </div>
  </div>
{/if}

<div class="card">
  <h2>Alle Workspaces</h2>
  <div class="table-wrap">
    <table>
      <thead>
        <tr><th>Workspace</th><th>Basis-Domain</th><th>Publish</th><th>Share</th><th>Profil</th></tr>
      </thead>
      <tbody>
        {#each workspaceList as ws (ws.id)}
          <tr>
            <td><strong>{ws.name}</strong><div class="muted small">{classificationLabel(ws.classification_policy)}</div></td>
            <td class="mono small">{ws.base_domain}</td>
            <td class="mono small">{ws.publish_host}</td>
            <td class="mono small">{ws.share_host}</td>
            <td class="small">{profileLabel(ws.security_profile)}</td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
</div>

<div class="card">
  <h2>Veröffentlichte Projekte</h2>
  {#if publishedProjects.length === 0}
    <p class="muted small">Keine aktiven Veröffentlichungen.</p>
  {:else}
    <div class="list">
      {#each publishedProjects as p (p.id)}
        <div class="list-item">
          <div class="title">
            <span>{p.title || p.slug}</span>
            <div class="meta mono">{p.publish_domain || p.publish_url}</div>
          </div>
          <a class="btn btn-sm" href={p.publish_url} target="_blank" rel="noopener noreferrer">Öffnen ↗</a>
        </div>
      {/each}
    </div>
  {/if}
</div>
