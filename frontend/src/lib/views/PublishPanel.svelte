<script lang="ts">
  import { api } from '../api';
  import { previousDeployment } from '../deployment-history';
  import { errorMessage, formatDate } from '../format';
  import { i18n } from '../i18n.svelte';
  import type { Deployment, LivePreview, Notify, PreviewShare, ValidationResult } from '../types';

  let {
    projectID,
    defaultSlug,
    confidential,
    notify,
    onchanged
  }: { projectID: string; defaultSlug: string; confidential: boolean; notify: Notify; onchanged: () => void } = $props();

  const t = i18n.t;

  let validation = $state<ValidationResult | null>(null);
  let deployments = $state<Deployment[]>([]);
  let slug = $state('');
  let confirmClassification = $state(false);
  let selection = $derived({
    slug: slug.trim() || defaultSlug,
    active: deployments.find((d) => d.active && d.slug === (slug.trim() || defaultSlug))
  });
  let allowIndexing = $derived(!confidential && (selection.active?.allow_indexing ?? false));
  let ready = $state(false);
  let preview = $state<PreviewShare | null>(null);
  let livePreview = $state<LivePreview | null>(null);
  let busy = $state(false);

  async function load() {
    const requested = projectID;
    ready = false;
    try {
      const [val, deps] = await Promise.all([api.validate(requested), api.deployments(requested)]);
      if (requested !== projectID) return;
      validation = val;
      deployments = deps;
      if (!slug) slug = deps.find((d) => d.active)?.slug ?? '';
      ready = true;
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  $effect(() => {
    void projectID;
    validation = null;
    deployments = [];
    preview = null;
    livePreview = null;
    void load();
  });

  async function publish(event: SubmitEvent) {
    event.preventDefault();
    if (!ready || busy) return;
    busy = true;
    try {
      // Inherit untouched preferences on the server, including concurrent opt-outs.
      const preference = selection.active?.allow_indexing === allowIndexing ? undefined : allowIndexing;
      const res = await api.publish(projectID, selection.slug, confirmClassification, preference);
      notify(t('notify.published', { url: res.deployment.publish_url || res.deployment.slug }));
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
    if (!confirm(t('confirm.unpublish'))) return;
    busy = true;
    try {
      const res = await api.unpublish(projectID);
      notify(t('notify.unpublished', { count: res.unpublished }));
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
      notify(t('notify.previewCreatedPrivate'));
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function createLivePreview() {
    busy = true;
    try {
      livePreview = await api.livePreview(projectID);
      notify(t('notify.livePreviewCreated'));
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function revokeLivePreview() {
    if (!livePreview) return;
    const requested = livePreview;
    busy = true;
    try {
      await api.revokeLivePreview(requested.id);
      if (livePreview?.id === requested.id) livePreview = null;
      notify(t('notify.livePreviewRevoked'));
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function rollback(dep: Deployment) {
    const target = previousDeployment(deployments, dep);
    if (!target || busy) return;
    if (!confirm(t('confirm.rollback', { slug: dep.slug, date: formatDate(target.created_at), snapshot: target.snapshot_id }))) return;
    busy = true;
    try {
      await api.rollback(dep.id);
      notify(t('notify.rollbackDone'));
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
      <h2>{t('publish.title')}</h2>
      {#if validation}
        {#if validation.valid}
          <div class="notice">{t('publish.valid')}</div>
        {:else}
          <div class="notice notice-warn">
            <strong>{t('publish.issues', { count: validation.issues.length })}</strong>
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
          <label for="publish-slug">{t('publish.publicSlug')}</label>
          <input id="publish-slug" disabled={!ready || busy} bind:value={slug} placeholder={t('projects.slugPlaceholder')} pattern="[a-z0-9][a-z0-9-]*" />
        </div>
        <label class="check">
          <input type="checkbox" bind:checked={confirmClassification} />
          {t('publish.confirmClassification')}
        </label>
        {#if !confidential}
          <label class="check">
            <input type="checkbox" style="min-width: 24px; min-height: 24px;" disabled={!ready || busy}
              aria-describedby="indexing-hint" bind:checked={allowIndexing} />
            {t('publish.allowIndexing')}
          </label>
          <p id="indexing-hint" class="muted small" style="margin: 0;">{t('publish.allowIndexingHint')}</p>
        {/if}
        <div class="row">
          <button type="submit" class="btn-primary" disabled={!ready || busy}>{t('action.publish')}</button>
          <button type="button" disabled={!ready || busy} onclick={unpublish}>{t('action.unpublish')}</button>
          <button type="button" disabled={busy} onclick={createPreview}>{t('publish.privatePreview')}</button>
          <button type="button" disabled={busy} onclick={createLivePreview}>{t('publish.livePreview')}</button>
        </div>
      </form>

      {#if preview}
        <div class="notice" style="margin-top: 0.85rem; margin-bottom: 0;">
          {t('publish.preview')}
          <a class="mono" href={preview.url} target="_blank" rel="noopener noreferrer">{preview.url}</a>
          <span class="muted small"> {t('publish.until', { date: formatDate(preview.expires_at) })}</span>
        </div>
      {/if}

      {#if livePreview?.url}
        <div class="notice" style="margin-top: 0.85rem; margin-bottom: 0;">
          <div class="notice-row">
            <span>{t('publish.livePreviewLabel')}
              <a class="mono" href={livePreview.url} target="_blank" rel="noopener noreferrer">{livePreview.url}</a>
              {#if livePreview.expires_at}<span class="muted small"> {t('publish.until', { date: formatDate(livePreview.expires_at) })}</span>{/if}</span>
            <button type="button" class="btn btn-sm" disabled={busy} onclick={revokeLivePreview}>{t('action.revoke')}</button>
          </div>
        </div>
      {/if}

      <p class="muted small" style="margin-top: 0.85rem;">
        {t('publish.hintPrefix')}
        <code class="mono">&lt;script defer src="/__spaces/reload.js" data-spaces-reload="prompt"&gt;&lt;/script&gt;</code>
        ({t('publish.hintOptional')} <code class="mono">data-spaces-reload="auto"</code> {t('publish.hintAuto')}
      </p>
    </div>
  </div>

  <div class="card">
    <h2>{t('publish.deployments')}</h2>
    {#if deployments.length === 0}
      <div class="empty">{t('publish.noDeployments')}</div>
    {:else}
      <div class="list">
        {#each deployments as dep (dep.id)}
          <div class="list-item">
            <div class="title">
              <span class="mono">{dep.slug}</span>
              {#if dep.active}<span class="badge badge-active">{t('status.active')}</span>{/if}
              <div class="meta">{formatDate(dep.created_at)} · {t('publish.snapshotPrefix')}<span class="mono">{dep.snapshot_id}</span> · {!confidential && dep.allow_indexing ? t('publish.indexed') : t('publish.notIndexed')}</div>
              {#if dep.publish_url}
                <div class="meta"><a href={dep.publish_url} target="_blank" rel="noopener noreferrer">{dep.publish_url} ↗</a></div>
              {/if}
            </div>
            {#if previousDeployment(deployments, dep)}
              <button type="button" class="btn btn-sm" disabled={busy} onclick={() => rollback(dep)}>
                {t('action.rollback')}
              </button>
            {/if}
          </div>
        {/each}
      </div>
    {/if}
  </div>
</div>
