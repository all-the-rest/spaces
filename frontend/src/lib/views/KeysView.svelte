<script lang="ts">
  import { api } from '../api';
  import { errorMessage, formatDate, fromDateTimeLocal, SCOPES } from '../format';
  import Modal from '../components/Modal.svelte';
  import type { APIKey, Notify } from '../types';

  let { notify }: { notify: Notify } = $props();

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
      notify('MCP-Schlüssel erstellt. Der Wert wird nur einmal angezeigt.');
      await load();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function revoke(key: APIKey) {
    if (!confirm(`Schlüssel „${key.name}“ widerrufen?`)) return;
    busy = true;
    try {
      await api.revokeKey(key.id);
      notify('Schlüssel widerrufen.');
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
      notify('Einmaliger Setup-Link erstellt (nur jetzt sichtbar).');
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }
</script>

<div class="page-head">
  <h1>MCP &amp; API-Schlüssel</h1>
  <button type="button" class="btn-primary" onclick={() => (showCreate = true)}>+ Neuer Schlüssel</button>
</div>

<div class="card">
  <h2>MCP-Endpunkt</h2>
  <p class="small muted">Remote-MCP (Streamable HTTP) nutzt denselben Origin und dieselben Berechtigungen wie die Verwaltung.</p>
  <div class="row">
    <code>{mcpEndpoint}</code>
    <span class="badge">Bearer-Token</span>
  </div>
  <div class="row" style="margin-top: 0.85rem;">
    <button type="button" class="btn btn-sm" disabled={busy} onclick={createSetupLink}>
      Einmaligen Setup-Token erstellen
    </button>
  </div>
  {#if setupToken}
    <div class="notice" style="margin-top: 0.85rem; margin-bottom: 0;">
      <strong>Einmaliger Setup-Token (nur jetzt sichtbar):</strong><br />
      <code>{setupToken}</code>
    </div>
  {/if}
</div>

{#if newKey?.key}
  <div class="notice">
    <strong>Neuer Schlüssel „{newKey.name}“ — nur einmal sichtbar:</strong><br />
    <code>{newKey.key}</code>
  </div>
{/if}

<div class="card">
  <h2>Schlüssel</h2>
  {#if keys.length === 0}
    <div class="empty">Keine API-Schlüssel vorhanden.</div>
  {:else}
    <div class="table-wrap">
      <table>
        <thead>
          <tr><th>Name</th><th>Benutzer</th><th>Scopes</th><th>Zuletzt genutzt</th><th>Ablauf</th><th></th></tr>
        </thead>
        <tbody>
          {#each keys as key (key.id)}
            <tr>
              <td><strong>{key.name}</strong>{#if key.revoked_at} <span class="badge badge-red">Widerrufen</span>{/if}</td>
              <td class="mono small">{key.user_id}</td>
              <td class="small">{key.scopes.join(', ')}</td>
              <td class="small">{formatDate(key.last_used_at)}</td>
              <td class="small">{formatDate(key.expires_at)}</td>
              <td>
                {#if !key.revoked_at}
                  <button type="button" class="btn btn-sm btn-danger" disabled={busy} onclick={() => revoke(key)}>
                    Widerrufen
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
  <Modal title="Neuer MCP-Schlüssel" onclose={() => (showCreate = false)}>
    <form class="stack" onsubmit={create}>
      <div class="field">
        <label for="key-name">Name</label>
        <input id="key-name" bind:value={form.name} placeholder="z. B. Claude Desktop" required />
      </div>
      <div class="field">
        <label for="key-user">Benutzer-ID (optional, Standard: eigenes Konto)</label>
        <input id="key-user" bind:value={form.user_id} />
      </div>
      <div class="field">
        <label for="key-expires">Ablauf (optional)</label>
        <input id="key-expires" type="datetime-local" bind:value={form.expires} />
      </div>
      <fieldset style="border: 1px solid var(--border); border-radius: 6px; padding: 0.65rem;">
        <legend class="small">Scopes</legend>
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
        <button type="button" onclick={() => (showCreate = false)}>Abbrechen</button>
        <button type="submit" class="btn-primary" disabled={busy || form.scopes.length === 0}>Erstellen</button>
      </div>
    </form>
  </Modal>
{/if}
