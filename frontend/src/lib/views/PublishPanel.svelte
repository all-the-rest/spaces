<script lang="ts">
  import { api } from '../api';
  import { errorMessage, formatDate } from '../format';
  import type { Deployment, Notify, PreviewShare, ValidationResult } from '../types';

  let {
    projectID,
    notify,
    onchanged
  }: { projectID: string; notify: Notify; onchanged: () => void } = $props();

  let validation = $state<ValidationResult | null>(null);
  let deployments = $state<Deployment[]>([]);
  let slug = $state('');
  let confirmClassification = $state(false);
  let preview = $state<PreviewShare | null>(null);
  let busy = $state(false);

  async function load() {
    const requested = projectID;
    try {
      const [val, deps] = await Promise.all([api.validate(requested), api.deployments(requested)]);
      if (requested !== projectID) return;
      validation = val;
      deployments = deps;
      if (!slug) slug = deps.find((d) => d.active)?.slug ?? '';
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  $effect(() => {
    void projectID;
    validation = null;
    deployments = [];
    preview = null;
    void load();
  });

  async function publish(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    try {
      const res = await api.publish(projectID, slug.trim(), confirmClassification);
      notify(`Veröffentlicht: ${res.deployment.publish_url || res.deployment.slug}`);
      confirmClassification = false;
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function unpublish() {
    if (!confirm('Alle aktiven Veröffentlichungen dieses Projekts deaktivieren?')) return;
    busy = true;
    try {
      const res = await api.unpublish(projectID);
      notify(`${res.unpublished} Veröffentlichung(en) deaktiviert.`);
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function createPreview() {
    busy = true;
    try {
      preview = await api.preview(projectID);
      notify('Privater Vorschau-Link erstellt.');
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function rollback(dep: Deployment) {
    if (!confirm(`Auf Deployment „${dep.slug}“ (${formatDate(dep.created_at)}) zurückrollen?`)) return;
    busy = true;
    try {
      await api.rollback(dep.id);
      notify('Rollback durchgeführt.');
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }
</script>

<div class="grid grid-2" style="align-items: start;">
  <div class="stack">
    <div class="card">
      <h2>Veröffentlichung</h2>
      {#if validation}
        {#if validation.valid}
          <div class="notice">Validierung erfolgreich — keine Probleme gefunden.</div>
        {:else}
          <div class="notice notice-warn">
            <strong>{validation.issues.length} Validierungshinweis(e)</strong>
            <ul style="margin: 0.4rem 0 0; padding-left: 1.2rem;">
              {#each validation.issues as issue}
                <li>{issue}</li>
              {/each}
            </ul>
          </div>
        {/if}
      {/if}

      <form class="stack" onsubmit={publish}>
        <div class="field">
          <label for="publish-slug">Öffentlicher Slug</label>
          <input id="publish-slug" bind:value={slug} placeholder="meine-seite" pattern="[a-z0-9][a-z0-9-]*" />
        </div>
        <label class="check">
          <input type="checkbox" bind:checked={confirmClassification} />
          Klassifizierung für externe Veröffentlichung bestätigen
        </label>
        <div class="row">
          <button type="submit" class="btn-primary" disabled={busy}>Veröffentlichen</button>
          <button type="button" disabled={busy} onclick={unpublish}>Veröffentlichung aufheben</button>
          <button type="button" onclick={createPreview}>Private Vorschau erstellen</button>
        </div>
      </form>

      {#if preview}
        <div class="notice" style="margin-top: 0.85rem; margin-bottom: 0;">
          Vorschau:
          <a class="mono" href={preview.url} target="_blank" rel="noopener noreferrer">{preview.url}</a>
          <span class="muted small"> (bis {formatDate(preview.expires_at)})</span>
        </div>
      {/if}
    </div>
  </div>

  <div class="card">
    <h2>Deployments</h2>
    {#if deployments.length === 0}
      <div class="empty">Noch keine Deployments.</div>
    {:else}
      <div class="list">
        {#each deployments as dep (dep.id)}
          <div class="list-item">
            <div class="title">
              <span class="mono">{dep.slug}</span>
              {#if dep.active}<span class="badge badge-active">Aktiv</span>{/if}
              <div class="meta">{formatDate(dep.created_at)} · Snapshot <span class="mono">{dep.snapshot_id}</span></div>
              {#if dep.publish_url}
                <div class="meta"><a href={dep.publish_url} target="_blank" rel="noopener noreferrer">{dep.publish_url} ↗</a></div>
              {/if}
            </div>
            <button type="button" class="btn btn-sm" disabled={busy} onclick={() => rollback(dep)}>
              Rollback
            </button>
          </div>
        {/each}
      </div>
    {/if}
  </div>
</div>
