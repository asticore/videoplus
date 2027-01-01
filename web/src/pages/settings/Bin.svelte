<script module lang="ts">
  export type Removed = { fileId: number; title: string; path: string; size: number; at: number }
</script>

<script lang="ts">
  import { api } from '../../lib/api'
  import { bytes, when } from '../../lib/format'

  /** Files set aside by Duplicates or Free up space. */
  let { removed, busy, run }: { removed: Removed[]; busy: boolean; run: (send: () => Promise<unknown>) => void } = $props()
  let asking = $state(0)
  const act = (send: () => Promise<unknown>) => {
    asking = 0
    run(send)
  }
</script>

{#if removed.length}
  <section class="panel stack">
    <h2>Removed files</h2>
    <p class="muted">These still use {bytes(removed.reduce((n, r) => n + r.size, 0))} until deleted for good.</p>
    <ul class="list">
      {#each removed as r (r.fileId)}
        <li>
          <span class="break">{r.path}<br /><small class="muted">{r.title} · {bytes(r.size)} · {when(r.at)}</small></span>
          {#if asking === r.fileId}
            <span class="row">Delete for good? This cannot be undone.
              <button class="danger" disabled={busy} onclick={() => act(() => api('DELETE', `/api/duplicates/removed/${r.fileId}`))}>Delete</button>
              <button class="quiet" onclick={() => (asking = 0)}>Cancel</button></span>
          {:else}
            <span class="row">
              <button disabled={busy} onclick={() => act(() => api('POST', `/api/duplicates/removed/${r.fileId}/restore`))}>Put back</button>
              <button class="quiet danger" disabled={busy} onclick={() => (asking = r.fileId)}>Delete for good</button></span>
          {/if}
        </li>
      {/each}
    </ul>
  </section>
{/if}
