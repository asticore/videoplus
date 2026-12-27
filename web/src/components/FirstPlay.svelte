<script lang="ts">
  import { get, message, type Item, type ItemDetail } from '../lib/api'
  import { onUpdate } from '../lib/app.svelte'
  import { go } from '../lib/router.svelte'

  let { done }: { done: () => void } = $props()
  type Health = { problems: { title: string; fix: string }[] }
  let count = $state(0)
  let first = $state<Item | null>(null)
  let scanned = $state(false)
  let problems = $state<Health['problems']>([])
  let error = $state('')

  /** Goes down from a show to its first episode. */
  async function playable(i: Item): Promise<Item | null> {
    if (i.playable) return i
    const child = (await get<ItemDetail>(`/api/items/${i.id}`)).children[0]
    return child ? playable(child) : null
  }
  async function look() {
    try {
      const page = await get<{ items: Item[]; total: number }>('/api/items?sort=added&limit=5')
      count = page.total
      for (const i of page.items) if (!first) first = await playable(i)
    } catch (e) { error = message(e) }
  }
  get<Health>('/api/health').then((h) => (problems = h.problems), () => {})
  void look()
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned') { scanned = true; void look() } }))
</script>

<h1>{first ? 'Ready to watch' : scanned ? 'No videos found yet' : 'Looking through your folder'}</h1>
{#if first}
  <p class="muted">Found {count} {count === 1 ? 'title' : 'titles'}{scanned ? '' : ' so far'}. Play one to check that everything works.</p>
{:else if scanned}
  <p class="muted">The folder has no video files that Video Plus knows. You can choose another one in Settings, Libraries.</p>
{:else}
  <p class="muted" role="status">A large library can take a few minutes. You don't have to wait here.</p>
{/if}
{#each problems as p (p.title)}<div class="problem"><strong>{p.title}</strong><p class="muted">{p.fix}</p></div>{/each}
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if first}<button class="primary" onclick={() => { done(); go(`/watch/${first!.id}`) }}>Play {first.parentTitle || first.title}</button>{/if}
<button class={first ? 'quiet' : 'primary'} onclick={done}>Go to the home page</button>

<style>
  .problem { padding: 14px 16px; border: 1px solid var(--line); border-radius: 12px; }
</style>
