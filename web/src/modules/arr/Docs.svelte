<script lang="ts" generics="T extends { id: number }">
  import type { Snippet } from 'svelte'
  import { api, get, message } from '../../lib/api'

  // A list that an admin manages: rows, and a form to add or change one.
  let { path, one, empty, name, detail, blank, form, start, tests = false, changed = () => {}, show = () => true }: {
    path: string; one: string; empty: string
    name: (x: T) => string; detail: (x: T) => string
    blank: () => T; form: Snippet<[T]>
    /** Shown instead of the add button, to choose what to add first. It gets a function that opens the form. */
    start?: Snippet<[(x: T) => void]>
    tests?: boolean; changed?: (all: T[]) => void
    /** Leaves rows out of the list. */
    show?: (x: T) => boolean
  } = $props()

  let all = $state<T[]>([])
  let open = $state<T | null>(null)
  let removing = $state<number | null>(null)
  let busy = $state(false)
  let error = $state('')
  let tested = $state<{ ok: boolean; message: string } | null>(null)

  async function run(fn: () => Promise<unknown>) {
    busy = true
    error = ''
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }
  const load = async () => { all = await get<T[]>(`/api/arr/${path}`); changed(all) }
  void run(load)

  function edit(x: T) {
    open = structuredClone($state.snapshot(x)) as T
    tested = null
    error = ''
  }
  const save = (e: SubmitEvent) => {
    e.preventDefault()
    void run(async () => {
      await api(open!.id ? 'PUT' : 'POST', `/api/arr/${path}${open!.id ? `/${open!.id}` : ''}`, open)
      open = null
      await load()
    })
  }
  const test = () => run(async () => { tested = null; tested = await api('POST', `/api/arr/${path}/test`, open) })
</script>

{#snippet editor()}
  {#if open}
    <form class="stack" onsubmit={save} oninput={() => (tested = null)}>
      {@render form(open)}
      {#if tested}<p class={tested.ok ? 'good' : 'error'} role="status">{tested.message || (tested.ok ? 'It works.' : 'It does not work.')}</p>{/if}
      {#if error}<p class="error" role="alert">{error}</p>{/if}
      <div class="row">
        <button class="primary" disabled={busy}>{open.id ? 'Save' : 'Add'}</button>
        {#if tests}<button type="button" disabled={busy} onclick={test}>{busy ? 'One moment…' : 'Test'}</button>{/if}
        <button type="button" class="quiet" onclick={() => { open = null; error = '' }}>Cancel</button>
        {#if open.id}<button type="button" class="quiet danger" onclick={() => { removing = open!.id; open = null }}>Delete</button>{/if}
      </div>
    </form>
  {/if}
{/snippet}

<ul class="list">
  {#each all.filter(show) as x (x.id)}
    <li>
      {#if open?.id === x.id}<div class="grow">{@render editor()}</div>
      {:else if removing === x.id}
        <span class="grow">Delete {name(x)}?</span>
        <button class="danger" disabled={busy} onclick={() => run(async () => { await api('DELETE', `/api/arr/${path}/${x.id}`); removing = null; await load() })}>Delete</button>
        <button class="quiet" onclick={() => (removing = null)}>Cancel</button>
      {:else}
        <div class="grow"><strong class="break">{name(x)}</strong><small class="muted break">{detail(x)}</small></div>
        <button aria-label="Change {name(x)}" onclick={() => edit(x)}>Change</button>
      {/if}
    </li>
  {:else}{#if !open && !busy}<li><p class="muted">{empty}</p></li>{/if}{/each}
</ul>
{#if error && !open}<p class="error" role="alert">{error}</p>{/if}
{#if open && !open.id}<div class="new">{@render editor()}</div>
{:else if !open}
  {#if start}{@render start(edit)}{:else}<div><button onclick={() => edit(blank())}>Add {one}</button></div>{/if}
{/if}

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .good { color: var(--good); }
  .new { border-top: 1px solid var(--line); padding-top: 16px; }
</style>
