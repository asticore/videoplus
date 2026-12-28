<script lang="ts">
  import { get, message } from '../../lib/api'
  import { duration, when } from '../../lib/format'
  import type { Play } from './api'

  let plays = $state<Play[] | null>(null)
  let error = $state('')
  get<Play[]>('/api/watching/history').then((p) => (plays = p), (e) => (error = message(e)))
</script>

<div class="stack">
  <h1>Your history</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if plays && !plays.length}<p class="muted">Nothing watched yet.</p>{/if}
  <ul class="list">
    {#each plays ?? [] as p (p.itemId + '-' + p.startedAt)}
      <li><a class="break" href="/item/{p.itemId}">{p.title}</a><span class="muted">{when(p.updatedAt)} · {duration(p.watchedMs)}</span></li>
    {/each}
  </ul>
</div>
