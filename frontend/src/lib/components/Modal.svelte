<script lang="ts">
  import { onMount } from 'svelte';
  import type { Snippet } from 'svelte';
  import { i18n } from '../i18n.svelte';

  const t = i18n.t;

  let {
    title,
    onclose,
    children
  }: { title: string; onclose: () => void; children: Snippet } = $props();

  let dialogEl = $state<HTMLDivElement | null>(null);

  // Move focus into the dialog, trap Tab, close on Escape, and restore
  // focus to the opener on teardown (WCAG 2.4.3 / 2.4.11 / 2.1.2).
  onMount(() => {
    const opener = document.activeElement as HTMLElement | null;
    const focusables = (): HTMLElement[] =>
      dialogEl
        ? Array.from(
            dialogEl.querySelectorAll<HTMLElement>(
              'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [href], [tabindex]:not([tabindex="-1"])'
            )
          ).filter((el) => el.offsetParent !== null)
        : [];
    const initial = focusables()[0] ?? dialogEl;
    initial?.focus();
    const onKeydown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        onclose();
        return;
      }
      if (event.key !== 'Tab') return;
      const items = focusables();
      if (items.length === 0) return;
      const first = items[0];
      const last = items[items.length - 1];
      // Focus escaped the dialog (backdrop click, focused control became
      // disabled/detached): pull Tab back inside instead of letting it walk
      // the page behind aria-modal="true".
      if (!dialogEl || !dialogEl.contains(document.activeElement)) {
        event.preventDefault();
        (event.shiftKey ? last : first).focus();
      } else if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    const onFocusIn = (event: FocusEvent) => {
      if (dialogEl && event.target instanceof Node && !dialogEl.contains(event.target)) {
        focusables()[0]?.focus();
      }
    };
    document.addEventListener('keydown', onKeydown, true);
    document.addEventListener('focusin', onFocusIn, true);
    return () => {
      document.removeEventListener('keydown', onKeydown, true);
      document.removeEventListener('focusin', onFocusIn, true);
      if (opener && opener.isConnected) opener.focus();
    };
  });
</script>

<div class="modal-backdrop">
  <div class="modal" role="dialog" aria-modal="true" aria-label={title} tabindex="-1" bind:this={dialogEl}>
    <div class="card-head">
      <h2>{title}</h2>
      <button type="button" class="btn-sm" onclick={onclose} aria-label={t('action.closeDialog')}>✕</button>
    </div>
    {@render children()}
  </div>
</div>
