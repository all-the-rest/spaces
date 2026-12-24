<script lang="ts">
  import { api } from '../api';
  import { parseDiffLines } from '../diff';
  import { errorMessage, formatBytes, formatDate } from '../format';
  import type { Notify, Snapshot, SnapshotDiff } from '../types';

  let {
    projectID,
    workspaceID,
    notify,
    onchanged
  }: { projectID: string; workspaceID: string; notify: Notify; onchanged: () => void } = $props();

  let snapshots = $state<Snapshot[]>([]);
  let loading = $state(false);
  let fromID = $state('');
  let toID = $state('');
  let diff = $state<SnapshotDiff | null>(null);
  let description = $state('');
  let busy = $state(false);
  let forkSlug = $state('');
  let showFork = $state(false);

  const diffLines = $derived(diff ? parseDiffLines(diff.diff) : []);

  async function load() {
    const requested = projectID;
    loading = true;
    try {
      const loaded = await api.snapshots(requested);
      if (requested !== projectID) return;
      snapshots = loaded;
      if (snapshots.length > 0) {
        if (!snapshots.some((s) => s.id === toID)) toID = snapshots[0].id;
        if (!snapshots.some((s) => s.id === fromID)) {
          fromID = snapshots.length > 1 ? snapshots[1].id : snapshots[0].id;
        }
      }
      if (fromID && toID && fromID !== toID) await compare();
      else diff = null;
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    void projectID;
    snapshots = [];
    fromID = '';
    toID = '';
    diff = null;
    void load();
  });

  async function compare() {
    if (!fromID || !toID) return;
    const requested = projectID;
    try {
      const result = await api.diff(requested, fromID, toID);
      if (requested !== projectID) return;
      diff = result;
    } catch (err) {
      diff = null;
      notify(errorMessage(err), 'error');
    }
  }

  async function createSnapshot(event: SubmitEvent) {
    event.preventDefault();
    busy = true;
    try {
      const res = await api.createSnapshot(projectID, { description: description.trim() });
      notify(res.created ? 'Snapshot erstellt.' : 'Inhalt unverändert — kein neues Snapshot nötig.');
      description = '';
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function restore(snapshotID: string) {
    if (!confirm('Gesamten Projektinhalt auf dieses Snapshot zurücksetzen?')) return;
    busy = true;
    try {
      const res = await api.restoreSnapshot(snapshotID);
      notify(`Wiederhergestellt (Revision ${res.revision}).`);
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function restoreFile(snapshotID: string, path: string) {
    busy = true;
    try {
      const res = await api.restoreFile(snapshotID, path);
      notify(`„${path}“ wiederhergestellt (Revision ${res.revision}).`);
      await load();
      onchanged();
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }

  async function fork(event: SubmitEvent) {
    event.preventDefault();
    if (!fromID) return;
    busy = true;
    try {
      const created = await api.forkSnapshot(fromID, workspaceID, forkSlug.trim());
      notify(`Projekt „${created.title || created.slug}“ aus Snapshot erstellt.`);
      showFork = false;
      forkSlug = '';
    } catch (err) {
      notify(errorMessage(err), 'error');
    } finally {
      busy = false;
    }
  }
</script>

<div class="grid grid-2" style="align-items: start;">
  <div class="card">
    <div class="card-head">
      <h2>Versionsverlauf</h2>
      {#if snapshots.length > 0}
        <button type="button" class="btn btn-sm" onclick={() => (showFork = !showFork)}>Fork</button>
      {/if}
    </div>
    <form class="stack" onsubmit={createSnapshot} style="margin-bottom: 1rem;">
      <div class="field">
        <label for="snap-desc">Manuelles Snapshot (Beschreibung)</label>
        <input id="snap-desc" bind:value={description} placeholder="z. B. vor dem Relaunch" />
      </div>
      <div class="row">
        <button type="submit" class="btn-primary btn-sm" disabled={busy}>Snapshot erstellen</button>
      </div>
    </form>

    {#if showFork}
      <form class="row" onsubmit={fork} style="margin-bottom: 1rem;">
        <div class="field" style="flex: 1;">
          <label for="fork-slug">Neuer Projekt-Slug (aus gewähltem „Von“-Snapshot)</label>
          <input id="fork-slug" bind:value={forkSlug} required pattern="[a-z0-9][a-z0-9-]*" />
        </div>
        <button type="submit" class="btn btn-sm" disabled={busy || !fromID}>Fork erstellen</button>
      </form>
    {/if}

    {#if loading && snapshots.length === 0}
      <p class="muted">Lade Snapshots…</p>
    {:else if snapshots.length === 0}
      <div class="empty">Noch keine Snapshots vorhanden.</div>
    {:else}
      <div class="list">
        {#each snapshots as snap (snap.id)}
          <div class="list-item">
            <div class="title">
              <span>{snap.description || snap.trigger}</span>
              {#if snap.protected}<span class="badge badge-green">Geschützt</span>{/if}
              <div class="meta mono">{snap.id} · {snap.manifest.length} Dateien · {formatDate(snap.created_at)}</div>
              <div class="meta">{snap.author || 'System'} · Auslöser: {snap.trigger}</div>
            </div>
            <button type="button" class="btn btn-sm btn-danger" disabled={busy} onclick={() => restore(snap.id)}>
              Wiederherstellen
            </button>
          </div>
        {/each}
      </div>
    {/if}
  </div>

  <div class="card">
    <div class="card-head">
      <h2>Diff</h2>
      <button type="button" class="btn btn-sm" disabled={!fromID || !toID} onclick={compare}>Vergleichen</button>
    </div>
    <div class="grid grid-2" style="margin-bottom: 0.85rem;">
      <div class="field">
        <label for="diff-from">Von</label>
        <select id="diff-from" bind:value={fromID} onchange={compare}>
          {#each snapshots as snap (snap.id)}
            <option value={snap.id}>{formatDate(snap.created_at)} · {snap.description || snap.trigger}</option>
          {/each}
        </select>
      </div>
      <div class="field">
        <label for="diff-to">Nach</label>
        <select id="diff-to" bind:value={toID} onchange={compare}>
          {#each snapshots as snap (snap.id)}
            <option value={snap.id}>{formatDate(snap.created_at)} · {snap.description || snap.trigger}</option>
          {/each}
        </select>
      </div>
    </div>

    {#if !diff}
      <p class="muted small">Zwei Snapshots auswählen, um Unterschiede anzuzeigen.</p>
    {:else if diff.changes.length === 0}
      <p class="muted small">Keine Änderungen zwischen diesen Snapshots.</p>
    {:else}
      <div class="table-wrap" style="margin-bottom: 0.85rem;">
        <table>
          <thead>
            <tr><th>Datei</th><th>Änderung</th><th>Größe</th><th></th></tr>
          </thead>
          <tbody>
            {#each diff.changes as change (change.path)}
              <tr>
                <td class="mono">{change.path}</td>
                <td><span class="badge">{change.operation}</span></td>
                <td class="small">{formatBytes(change.before_size)} → {formatBytes(change.after_size)}</td>
                <td>
                  <button
                    type="button"
                    class="btn btn-sm"
                    disabled={busy}
                    onclick={() => restoreFile(fromID, change.path)}
                  >
                    Auf „Von“ zurücksetzen
                  </button>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
      <div class="diff" aria-label="Unified Diff">
        {#each diffLines as line}
          <span class="diff-line diff-{line.kind}">{line.text || ' '}</span>
        {/each}
      </div>
    {/if}
  </div>
</div>
