<script lang="ts">
  import { get, message, type Folder } from '../lib/api'

  /** nodeId is the computer to browse. 1 is the main server. */
  let { choose, cancel, nodeId = 1 }: { choose: (f: Folder) => void; cancel: () => void; nodeId?: number } = $props()
  type Listing = { path: string; parent: string | null; folders: { name: string; path: string }[] }
  let at = $state<Listing | null>(null)
  let typed = $state('')
  let error = $state('')

  let run = 0
  async function open(path: string) {
    error = ''
    const mine = ++run
    const before = typed
    try {
      const listing = await get<Listing>(`/api/browse?node=${nodeId}&path=${encodeURIComponent(path)}`)
      if (mine !== run) return
      at = listing
      // Keep what was typed while the list was still on its way.
      if (typed === before) typed = listing.path
    } catch (e) { if (mine === run) error = message(e) }
  }
  void open('')

  function enter(e: KeyboardEvent) {
    if (e.key !== 'Enter') return
    e.preventDefault()
    void open(typed)
  }
</script>

<div class="picker stack">
  <div class="row">
    <input aria-label="Folder path" bind:value={typed} onkeydown={enter} />
    <button type="button" onclick={() => open(typed)}>Open</button>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if at}
    <ul>
      {#if at.parent !== null}<li><button type="button" class="quiet" onclick={() => open(at!.parent!)}>↑ Up one folder</button></li>{/if}
      {#each at.folders as f (f.path)}<li><button type="button" class="quiet" onclick={() => open(f.path)}>{f.name}</button></li>{/each}
      {#if !at.folders.length}<li class="muted empty">No folders in here</li>{/if}
    </ul>
  {/if}
  <div class="row">
    <button type="button" class="primary" disabled={!at?.path} onclick={() => choose({ nodeId, path: at!.path })}>Use this folder</button>
    <button type="button" class="quiet" onclick={cancel}>Cancel</button>
  </div>
</div>

<style>
  .picker { border: 1px solid var(--line); border-radius: var(--radius); padding: 14px; }
  .row { flex-wrap: nowrap; }
  ul { list-style: none; margin: 0; padding: 0; max-height: 260px; overflow-y: auto; }
  li button { width: 100%; justify-content: flex-start; white-space: normal; text-align: left; }
  .empty { padding: 10px 16px; }
</style>
