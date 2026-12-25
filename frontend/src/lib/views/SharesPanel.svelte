<script lang="ts">
  import { api } from '../api';
  import {
    errorMessage,
    formatDate,
    fromDateTimeLocal,
    shareUrl,
    toDateTimeLocal
  } from '../format';
  import { i18n } from '../i18n.svelte';
  import type { Notify, Share, Workspace } from '../types';

  let {
    projectID,
    workspace,
    notify,
    onchanged
  }: { projectID: string; workspace: Workspace | undefined; notify: Notify; onchanged: () => void } = $props();

  const t = i18n.t;

  let shares = $state<Share[]>([]);
  let createdToken = $state('');
  let busy = $state(false);
  let label = $state('');
  let password = $state('');
  let expires = $state('');
  let confirmClassification = $state(false);
  let editing = $state<Share | null>(null);
  let editLabel = $state('');
  let editPassword = $state('');
  let editExpires = $state('');

  async function load() {
    try {
      shares = await api.shares(projectID);
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  $effect(() => {
    void projectID;
    shares = [];
    createdToken = '';
    editing = null;
    void load();
  });

  async function create(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    try {
      const share = await api.createShare({
        project_id: projectID,
        label: label.trim(),
        password: password || undefined,
        expires_at: fromDateTimeLocal(expires) || undefined,
        confirm_classification: confirmClassification
      });
      createdToken = share.token ?? '';
      label = '';
      password = '';
      expires = '';
      confirmClassification = false;
      notify(t('notify.shareCreated'));
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function revoke(share: Share) {
    if (!confirm(t('confirm.revokeShare'))) return;
    busy = true;
    try {
      await api.revokeShare(share.id);
      notify(t('notify.shareRevoked'));
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  function startEdit(share: Share) {
    editing = share;
    editLabel = share.label;
    editPassword = '';
    editExpires = toDateTimeLocal(share.expires_at);
  }

  async function saveEdit(event: SubmitEvent) {
    event.preventDefault();
    if (!editing) return;
    busy = true;
    try {
      await api.updateShare(editing.id, {
        label: editLabel,
        password: editPassword || undefined,
        expires_at: fromDateTimeLocal(editExpires)
      });
      editing = null;
      notify(t('notify.shareUpdated'));
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  const host = $derived(workspace?.share_host ?? '');
</script>

{#if createdToken}
  <div class="notice">
    <strong>{t('shares.newTitle')}</strong><br />
    <a class="mono" href={shareUrl(host, createdToken)} target="_blank" rel="noopener noreferrer">
      {shareUrl(host, createdToken)}
    </a>
  </div>
{/if}

<div class="grid grid-2" style="align-items: start;">
  <div class="card">
    <h2>{t('shares.createTitle')}</h2>
    <form class="stack" onsubmit={create}>
      <div class="field">
        <label for="share-label">{t('label.label')}</label>
        <input id="share-label" bind:value={label} placeholder={t('shares.labelPlaceholder')} />
      </div>
      <div class="field">
        <label for="share-password">{t('shares.password')}</label>
        <input id="share-password" type="password" bind:value={password} autocomplete="new-password" />
      </div>
      <div class="field">
        <label for="share-expires">{t('shares.expiresOptional')}</label>
        <input id="share-expires" type="datetime-local" bind:value={expires} />
      </div>
      <label class="check">
        <input type="checkbox" bind:checked={confirmClassification} />
        {t('shares.confirmClassification')}
      </label>
      <button type="submit" class="btn-primary" disabled={busy}>{t('shares.createTitle')}</button>
    </form>
  </div>

  <div class="card">
    <h2>{t('shares.existing')}</h2>
    {#if shares.length === 0}
      <div class="empty">{t('shares.empty')}</div>
    {:else}
      <div class="list">
        {#each shares as share (share.id)}
          <div class="list-item">
            <div class="title">
              <span>{share.label || t('shares.fallbackLabel')}</span>
              {#if share.revoked_at}<span class="badge badge-red">{t('status.revoked')}</span>{/if}
              <div class="meta mono">{share.id}</div>
              <div class="meta">
                {t('shares.created', { date: formatDate(share.created_at) })} · {t('shares.expires', { date: formatDate(share.expires_at) })}
              </div>
            </div>
            {#if !share.revoked_at}
              <button type="button" class="btn btn-sm" onclick={() => startEdit(share)}>{t('action.edit')}</button>
              <button type="button" class="btn btn-sm btn-danger" disabled={busy} onclick={() => revoke(share)}>
                {t('action.revoke')}
              </button>
            {/if}
          </div>
          {#if editing?.id === share.id}
            <form class="stack" style="padding: 0.75rem; background: var(--surface-2); border-radius: 6px;" onsubmit={saveEdit}>
              <div class="field">
                <label for="edit-share-label">{t('label.label')}</label>
                <input id="edit-share-label" bind:value={editLabel} />
              </div>
              <div class="field">
                <label for="edit-share-password">{t('shares.newPassword')}</label>
                <input id="edit-share-password" type="password" bind:value={editPassword} autocomplete="new-password" />
              </div>
              <div class="field">
                <label for="edit-share-expires">{t('shares.expiresLabel')}</label>
                <input id="edit-share-expires" type="datetime-local" bind:value={editExpires} />
              </div>
              <div class="row">
                <button type="submit" class="btn-primary btn-sm" disabled={busy}>{t('action.save')}</button>
                <button type="button" class="btn btn-sm" onclick={() => (editing = null)}>{t('action.cancel')}</button>
              </div>
            </form>
          {/if}
        {/each}
      </div>
    {/if}
  </div>
</div>
