<script lang="ts">
  import { api } from '../api';
  import { errorMessage, formatDate, fromDateTimeLocal, SCOPES } from '../format';
  import { i18n } from '../i18n.svelte';
  import Modal from '../components/Modal.svelte';
  import type { APIKey, Notify } from '../types';

  let { notify }: { notify: Notify } = $props();

  const t = i18n.t;

  let keys = $state<APIKey[]>([]);
  let showCreate = $state(false);
  let busy = $state(false);
  let newKey = $state<APIKey | null>(null);
  let setupToken = $state('');
  let form = $state({ name: '', user_id: '', expires: '', scopes: ['projects:read', 'files:read'] as string[] });

  const mcpEndpoint = $derived(
    typeof window !== 'undefined' ? `${window.location.origin}/mcp` : '/mcp'
  );

  async function load() {
    try {
      keys = await api.keys();
    } catch (err) {
      notify(errorMessage(err), 'error');
    }
  }

  $effect(() => {
    void load();
  });

  function toggleScope(scope: string) {
    form.scopes = form.scopes.includes(scope)
      ? form.scopes.filter((s) => s !== scope)
      : [...form.scopes, scope];
  }

  async function create(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    try {
      newKey = await api.createKey({
        name: form.name.trim(),
        user_id: form.user_id.trim() || undefined,
        scopes: form.scopes,
        expires_at: fromDateTimeLocal(form.expires) || undefined
      });
      showCreate = false;
      form = { name: '', user_id: '', expires: '', scopes: ['projects:read', 'files:read'] };
      notify(t('notify.keyCreated'));
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function revoke(key: APIKey) {
    if (!confirm(t('confirm.revokeKey', { name: key.name }))) return;
    busy = true;
    try {
      await api.revokeKey(key.id);
      notify(t('notify.keyRevoked'));
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function createSetupLink() {
    busy = true;
    try {
      const res = await api.setupLink();
      setupToken = res.setup_token;
      notify(t('notify.setupTokenCreated'));
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }
</script>

<div class="page-head">
  <h1>{t('keys.title')}</h1>
  <button type="button" class="btn-primary" onclick={() => (showCreate = true)}>{t('keys.new')}</button>
</div>

<div class="card">
  <h2>{t('keys.endpoint')}</h2>
  <p class="small muted">{t('keys.endpointHint')}</p>
  <div class="row">
    <code>{mcpEndpoint}</code>
    <span class="badge">{t('keys.bearer')}</span>
  </div>
  <div class="row" style="margin-top: 0.85rem;">
    <button type="button" class="btn btn-sm" disabled={busy} onclick={createSetupLink}>
      {t('keys.createSetupToken')}
    </button>
  </div>
  {#if setupToken}
    <div class="notice" style="margin-top: 0.85rem; margin-bottom: 0;">
      <strong>{t('keys.setupTokenNotice')}</strong><br />
      <code>{setupToken}</code>
    </div>
  {/if}
</div>

{#if newKey?.key}
  <div class="notice">
    <strong>{t('keys.newKeyNotice', { name: newKey.name })}</strong><br />
    <code>{newKey.key}</code>
  </div>
{/if}

<div class="card">
  <h2>{t('keys.list')}</h2>
  {#if keys.length === 0}
    <div class="empty">{t('keys.empty')}</div>
  {:else}
    <div class="table-wrap">
      <table>
        <thead>
          <tr><th>{t('label.name')}</th><th>{t('table.user')}</th><th>{t('table.scopes')}</th><th>{t('table.lastUsed')}</th><th>{t('table.expires')}</th><th></th></tr>
        </thead>
        <tbody>
          {#each keys as key (key.id)}
            <tr>
              <td><strong>{key.name}</strong>{#if key.revoked_at} <span class="badge badge-red">{t('status.revoked')}</span>{/if}</td>
              <td class="mono small">{key.user_id}</td>
              <td class="small">{key.scopes.join(', ')}</td>
              <td class="small">{formatDate(key.last_used_at)}</td>
              <td class="small">{formatDate(key.expires_at)}</td>
              <td>
                {#if !key.revoked_at}
                  <button type="button" class="btn btn-sm btn-danger" disabled={busy} onclick={() => revoke(key)}>
                    {t('action.revoke')}
                  </button>
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</div>

{#if showCreate}
  <Modal title={t('keys.createTitle')} onclose={() => (showCreate = false)}>
    <form class="stack" onsubmit={create}>
      <div class="field">
        <label for="key-name">{t('label.name')}</label>
        <input id="key-name" bind:value={form.name} placeholder={t('keys.namePlaceholder')} required />
      </div>
      <div class="field">
        <label for="key-user">{t('keys.userLabel')}</label>
        <input id="key-user" bind:value={form.user_id} />
      </div>
      <div class="field">
        <label for="key-expires">{t('keys.expiresOptional')}</label>
        <input id="key-expires" type="datetime-local" bind:value={form.expires} />
      </div>
      <fieldset style="border: 1px solid var(--border); border-radius: 6px; padding: 0.65rem;">
        <legend class="small">{t('table.scopes')}</legend>
        <div class="grid grid-2">
          {#each SCOPES as scope}
            <label class="check">
              <input type="checkbox" checked={form.scopes.includes(scope)} onchange={() => toggleScope(scope)} />
              {scope}
            </label>
          {/each}
        </div>
      </fieldset>
      <div class="modal-actions">
        <button type="button" onclick={() => (showCreate = false)}>{t('action.cancel')}</button>
        <button type="submit" class="btn-primary" disabled={busy || form.scopes.length === 0}>{t('action.create')}</button>
      </div>
    </form>
  </Modal>
{/if}
