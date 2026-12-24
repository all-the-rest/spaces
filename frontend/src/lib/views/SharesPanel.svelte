<script lang="ts">
  import { api } from '../api';
  import {
    errorMessage,
    formatDate,
    fromDateTimeLocal,
    shareUrl,
    toDateTimeLocal
  } from '../format';
  import type { Notify, Share, Workspace } from '../types';

  let {
    projectID,
    workspace,
    notify,
    onchanged
  }: { projectID: string; workspace: Workspace | undefined; notify: Notify; onchanged: () => void } = $props();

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
      notify('Freigabe erstellt. Link wird nur einmal angezeigt.');
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function revoke(share: Share) {
    if (!confirm('Freigabe sofort widerrufen?')) return;
    busy = true;
    try {
      await api.revokeShare(share.id);
      notify('Freigabe widerrufen.');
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
      notify('Freigabe aktualisiert.');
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
    <strong>Neue Freigabe (nur jetzt sichtbar):</strong><br />
    <a class="mono" href={shareUrl(host, createdToken)} target="_blank" rel="noopener noreferrer">
      {shareUrl(host, createdToken)}
    </a>
  </div>
{/if}

<div class="grid grid-2" style="align-items: start;">
  <div class="card">
    <h2>Freigabe erstellen</h2>
    <form class="stack" onsubmit={create}>
      <div class="field">
        <label for="share-label">Bezeichnung</label>
        <input id="share-label" bind:value={label} placeholder="z. B. Entwurf für Kunde" />
      </div>
      <div class="field">
        <label for="share-password">Passwort (optional)</label>
        <input id="share-password" type="password" bind:value={password} autocomplete="new-password" />
      </div>
      <div class="field">
        <label for="share-expires">Ablauf (optional)</label>
        <input id="share-expires" type="datetime-local" bind:value={expires} />
      </div>
      <label class="check">
        <input type="checkbox" bind:checked={confirmClassification} />
        Externe Freigabe trotz Klassifizierung bestätigen
      </label>
      <button type="submit" class="btn-primary" disabled={busy}>Freigabe erstellen</button>
    </form>
  </div>

  <div class="card">
    <h2>Bestehende Freigaben</h2>
    {#if shares.length === 0}
      <div class="empty">Keine Freigaben vorhanden.</div>
    {:else}
      <div class="list">
        {#each shares as share (share.id)}
          <div class="list-item">
            <div class="title">
              <span>{share.label || 'Freigabe'}</span>
              {#if share.revoked_at}<span class="badge badge-red">Widerrufen</span>{/if}
              <div class="meta mono">{share.id}</div>
              <div class="meta">
                Erstellt: {formatDate(share.created_at)} · Ablauf: {formatDate(share.expires_at)}
              </div>
            </div>
            {#if !share.revoked_at}
              <button type="button" class="btn btn-sm" onclick={() => startEdit(share)}>Bearbeiten</button>
              <button type="button" class="btn btn-sm btn-danger" disabled={busy} onclick={() => revoke(share)}>
                Widerrufen
              </button>
            {/if}
          </div>
          {#if editing?.id === share.id}
            <form class="stack" style="padding: 0.75rem; background: var(--surface-2); border-radius: 6px;" onsubmit={saveEdit}>
              <div class="field">
                <label for="edit-share-label">Bezeichnung</label>
                <input id="edit-share-label" bind:value={editLabel} />
              </div>
              <div class="field">
                <label for="edit-share-password">Neues Passwort (leer = unverändert)</label>
                <input id="edit-share-password" type="password" bind:value={editPassword} autocomplete="new-password" />
              </div>
              <div class="field">
                <label for="edit-share-expires">Ablauf</label>
                <input id="edit-share-expires" type="datetime-local" bind:value={editExpires} />
              </div>
              <div class="row">
                <button type="submit" class="btn-primary btn-sm" disabled={busy}>Speichern</button>
                <button type="button" class="btn btn-sm" onclick={() => (editing = null)}>Abbrechen</button>
              </div>
            </form>
          {/if}
        {/each}
      </div>
    {/if}
  </div>
</div>
