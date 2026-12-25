<script lang="ts">
  import type { Snippet } from 'svelte';
  import { i18n } from '../i18n.svelte';

  const t = i18n.t;

  let {
    title,
    onclose,
    children
  }: { title: string; onclose: () => void; children: Snippet } = $props();
</script>

<div class="modal-backdrop">
  <div class="modal" role="dialog" aria-modal="true" aria-label={title}>
    <div class="card-head">
      <h2>{title}</h2>
      <button type="button" class="btn-sm" onclick={onclose} aria-label={t('action.closeDialog')}>✕</button>
    </div>
    {@render children()}
  </div>
</div>
