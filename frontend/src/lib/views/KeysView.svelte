<script lang="ts">
  import { tick } from 'svelte';
  import { api } from '../api';
  import { copyText, errorMessage, formatDate, fromDateTimeLocal, SCOPE_GROUPS, SCOPES } from '../format';
  import { i18n } from '../i18n.svelte';
  import Modal from '../components/Modal.svelte';
  import type { APIKey, APIKeyReveal, Notify } from '../types';

  let { notify }: { notify: Notify } = $props();

  const t = i18n.t;

  let keys = $state<APIKey[]>([]);
  let showCreate = $state(false);
  let busy = $state(false);
  let newKey = $state<APIKey | null>(null);
  let setupToken = $state('');
  let reveals = $state<Record<string, APIKeyReveal>>({});
  let revealKey = $state<APIKey | null>(null);
  let revealBusy = $state<string | null>(null);
  let copiedField = $state<string | null>(null);
  let form = $state({ name: '', user_id: '', expires: '', scopes: ['projects:read', 'files:read'] as string[] });

  const mcpEndpoint = $derived(
    typeof window !== 'undefined' ? `${window.location.origin}/mcp` : '/mcp'
  );

  const createdUrl = $derived(newKey ? keyUrl(newKey) : '');
  const createdKey = $derived(newKey?.key ?? '');
  const createdName = $derived(newKey?.name ?? '');
  const revealed = $derived(revealKey ? reveals[revealKey.id] : undefined);
  const revealedKeyId = $derived(revealKey?.id ?? '');
  const revealedName = $derived(revealKey?.name ?? '');

  // The server is the single writer of the /mcp/<secret> URL (httpapi.mcpURL);
  // the UI never reconstructs it from raw secret material.
  function keyUrl(key: APIKey): string {
    return key.url ?? '';
  }

  // Captured before revealBusy disables the button (which would drop focus
  // to <body> before the modal mounts); restored on close.
  let revealOpener: HTMLElement | null = null;

  async function closeReveal() {
    const id = revealKey?.id;
    revealKey = null;
    copiedField = null;
    if (id && reveals[id]) {
      const next = { ...reveals };
      delete next[id];
      reveals = next;
    }
    await tick();
    revealOpener?.focus();
    revealOpener = null;
  }

  function isExpired(key: APIKey): boolean {
    if (!key.expires_at) return false;
    const ts = Date.parse(key.expires_at);
    return !Number.isNaN(ts) && ts <= Date.now();
  }

  function allSelected(): boolean {
    return SCOPES.every((scope) => form.scopes.includes(scope));
  }

  function groupSelected(scopes: readonly string[]): boolean {
    return scopes.every((scope) => form.scopes.includes(scope));
  }

  function setAllScopes(): void {
    form.scopes = allSelected() ? [] : [...SCOPES];
  }

  function setGroupScopes(scopes: readonly string[], select: boolean): void {
    if (select) {
      form.scopes = [...new Set([...form.scopes, ...scopes])];
    } else {
      const remove = new Set(scopes);
      form.scopes = form.scopes.filter((scope) => !remove.has(scope));
    }
  }

  function toggleGroup(scopes: readonly string[]): void {
    setGroupScopes(scopes, !groupSelected(scopes));
  }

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

  async function copy(field: string, value: string) {
    if (!value) return;
    // Reset first so repeated copies update the button label (and thus its
    // accessible name) and announce again to assistive technology.
    copiedField = null;
    if (await copyText(value)) {
      copiedField = field;
      notify(t('notify.copied'));
    } else {
      notify(t('keys.copyFailed'), 'error');
    }
  }

  async function create(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    copiedField = null;
    try {
      newKey = await api.createKey({
        name: form.name.trim(),
        user_id: form.user_id.trim() || undefined,
        scopes: form.scopes,
        expires_at: fromDateTimeLocal(form.expires) || undefined
      });
      showCreate = false;
      await tick();
      document
        .querySelector<HTMLInputElement>('[data-testid="mcp-create-result"] input')
        ?.focus();
      form = { name: '', user_id: '', expires: '', scopes: ['projects:read', 'files:read'] };
      notify(t('notify.keyCreated'));
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function reveal(key: APIKey) {
    revealOpener = document.activeElement as HTMLElement | null;
    revealBusy = key.id;
    let succeeded = false;
    try {
      const res = await api.revealKey(key.id);
      reveals = { ...reveals, [key.id]: res };
      copiedField = null;
      revealKey = key;
      succeeded = true;
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      revealBusy = null;
      if (!succeeded) {
        // Error path: no modal mounts, and disabling the button above
        // blurred it to <body>. Return focus to the opener once re-enabled.
        await tick();
        revealOpener?.focus();
        revealOpener = null;
      }
    }
  }

  async function dismissCreated() {
    newKey = null;
    await tick();
    document.getElementById('keys-new')?.focus();
  }

  async function revoke(key: APIKey) {
    if (!confirm(t('confirm.revokeKey', { name: key.name }))) return;
    busy = true;
    try {
      await api.revokeKey(key.id);
      if (revealKey?.id === key.id) revealKey = null;
      if (reveals[key.id]) {
        const next = { ...reveals };
        delete next[key.id];
        reveals = next;
      }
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
  <button type="button" class="btn-primary" id="keys-new" onclick={() => (showCreate = true)}>{t('keys.new')}</button>
</div>

<div class="card">
  <h2>{t('keys.endpoint')}</h2>
  <p class="small muted">{t('keys.endpointHint')}</p>
  <div class="row">
    <code>{mcpEndpoint}</code>
    <span class="badge">{t('keys.bearer')}</span>
  </div>
  <p class="small muted" style="margin-top: 0.65rem;">{t('keys.urlHint')}</p>
  <div class="row" style="margin-top: 0.85rem;">
    <button type="button" class="btn btn-sm" disabled={busy} onclick={createSetupLink}>
      {t('keys.createSetupToken')}
    </button>
  </div>
  <p class="small muted" style="margin-top: 0.5rem;">{t('keys.setupHint')}</p>
  {#if setupToken}
    <div class="notice" style="margin-top: 0.85rem; margin-bottom: 0;">
      <strong>{t('keys.setupTokenNotice')}</strong>
      <div class="secret-row" style="margin-top: 0.5rem;">
        <code>{setupToken}</code>
        <button type="button" class="btn btn-sm" onclick={() => copy('setup', setupToken)}>
          {copiedField === 'setup' ? t('keys.tokenCopied') : t('keys.copyToken')}
        </button>
      </div>
    </div>
  {/if}
</div>

{#if newKey && createdUrl}
  <div class="card" style="border-color: var(--accent);" data-testid="mcp-create-result">
    <h2>{t('keys.createdTitle', { name: createdName })}</h2>
    <p class="small muted">{t('keys.secretWarning')}</p>
    <div class="secret-row">
      <input type="text" readonly value={createdUrl} aria-label={t('keys.revealUrlLabel')} onclick={(e) => e.currentTarget.select()} />
      <button type="button" class="btn btn-sm btn-primary" onclick={() => copy('new-url', createdUrl)}>
        {copiedField === 'new-url' ? t('keys.copied') : t('keys.copyUrl')}
      </button>
      {#if createdKey}
        <button type="button" class="btn btn-sm" onclick={() => copy('new-token', createdKey)}>
          {copiedField === 'new-token' ? t('keys.tokenCopied') : t('keys.copyToken')}
        </button>
      {/if}
      <button type="button" class="btn btn-sm" onclick={dismissCreated}>{t('keys.done')}</button>
    </div>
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
              <td>
                <strong>{key.name}</strong>
                {#if key.revoked_at}
                  <span class="badge badge-red">{t('status.revoked')}</span>
                {:else if isExpired(key)}
                  <span class="badge badge-red">{t('status.expired')}</span>
                {:else}
                  <span class="badge badge-green">{t('status.active')}</span>
                {/if}
              </td>
              <td class="mono small">{key.user_id}</td>
              <td class="small">{key.scopes.join(', ')}</td>
              <td class="small">{formatDate(key.last_used_at)}</td>
              <td class="small">{formatDate(key.expires_at)}</td>
              <td>
                <div class="row" style="gap: 0.4rem; flex-wrap: nowrap;">
                  {#if !key.revoked_at && key.secret_available && !isExpired(key)}
                    <button
                      type="button"
                      class="btn btn-sm"
                      disabled={revealBusy === key.id}
                      aria-busy={revealBusy === key.id}
                      aria-label={revealBusy === key.id
                        ? `${t('keys.revealing')} — ${key.name}`
                        : `${t('keys.reveal')} — ${key.name}`}
                      onclick={() => reveal(key)}
                    >
                      {revealBusy === key.id ? t('keys.revealing') : t('keys.reveal')}
                    </button>
                  {:else if !key.revoked_at && !key.secret_available && !isExpired(key)}
                    <span class="small muted">{t('keys.legacyHint')}</span>
                  {/if}
                  {#if !key.revoked_at}
                    <button type="button" class="btn btn-sm btn-danger" disabled={busy} onclick={() => revoke(key)}>
                      {t('action.revoke')}
                    </button>
                  {/if}
                </div>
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
      <fieldset class="permission-picker" aria-describedby="keys-permissions-hint">
        <legend class="small"><strong>{t('keys.permissionsLegend')}</strong></legend>
        <p class="small muted" id="keys-permissions-hint">{t('keys.permissionsHint')}</p>
        <div class="row-between permission-all">
          <label class="check">
            <input type="checkbox" checked={allSelected()} onchange={setAllScopes} />
            <strong>{t('keys.allScopes')}</strong>
          </label>
          <span class="badge" id="keys-scope-summary">{t('keys.scopeSummary', { selected: form.scopes.length, total: SCOPES.length })}</span>
        </div>
        {#each SCOPE_GROUPS as group (group.id)}
          <div class="permission-group">
            <div class="row-between">
              <h3>{t(group.labelKey)}</h3>
              <label class="check">
                <input type="checkbox" checked={groupSelected(group.scopes)} onchange={() => toggleGroup(group.scopes)} />
                <span class="small">{t('keys.scopeGroupAll', { group: t(group.labelKey) })}</span>
              </label>
            </div>
            <div class="grid grid-2">
              {#each group.scopes as scope}
                <label class="permission-option">
                  <input type="checkbox" checked={form.scopes.includes(scope)} onchange={() => toggleScope(scope)} />
                  <span>
                    <strong>{t(`scope.${scope}.label`)}</strong>
                    <span class="small muted">{t(`scope.${scope}.desc`)}</span>
                    <span class="scope-id mono">{scope}</span>
                  </span>
                </label>
              {/each}
            </div>
          </div>
        {/each}
      </fieldset>
      <div class="modal-actions">
        <button type="button" onclick={() => (showCreate = false)}>{t('action.cancel')}</button>
        <button type="submit" class="btn-primary" disabled={busy || form.scopes.length === 0} aria-describedby="keys-scope-summary">{t('action.create')}</button>
      </div>
    </form>
  </Modal>
{/if}

{#if revealKey && revealed}
  <Modal title={t('keys.revealTitle', { name: revealedName })} onclose={closeReveal}>
    <p class="small muted">{t('keys.revealNotice', { count: revealed.reveal_count })}</p>
    <div class="stack">
      <div class="secret-row">
        <input
          type="text"
          readonly
          value={revealed.url}
          aria-label={t('keys.revealUrlLabel')}
          onclick={(e) => e.currentTarget.select()}
        />
        <button type="button" class="btn btn-sm btn-primary" onclick={() => copy(`url-${revealedKeyId}`, revealed.url)}>
          {copiedField === `url-${revealedKeyId}` ? t('keys.copied') : t('keys.copyUrl')}
        </button>
        <button type="button" class="btn btn-sm" onclick={() => copy(`token-${revealedKeyId}`, revealed.secret)}>
          {copiedField === `token-${revealedKeyId}` ? t('keys.tokenCopied') : t('keys.copyToken')}
        </button>
      </div>
      <p class="small muted">{t('keys.secretWarning')}</p>
      <div class="modal-actions">
        <button type="button" onclick={closeReveal}>{t('keys.done')}</button>
      </div>
    </div>
  </Modal>
{/if}
