<script lang="ts">
  import type { Snippet } from 'svelte'
  let { title, close, children }: { title: string; close: () => void; children: Snippet } = $props()
  const show = (node: HTMLDialogElement) => { node.showModal() }
</script>

<dialog {@attach show} onclose={close} aria-label={title}>
  <div class="stack">
    <div class="row spread"><h2>{title}</h2><button class="quiet" onclick={close}>Close</button></div>
    {@render children()}
  </div>
</dialog>

<style>
  dialog { width: min(560px, calc(100vw - 24px)); max-height: calc(100dvh - 24px); padding: 20px; border: 1px solid var(--line); border-radius: 14px; background: var(--panel); color: var(--text); }
  dialog::backdrop { background: #000a; }
</style>
