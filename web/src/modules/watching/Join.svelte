<script lang="ts">
  import { get, message } from '../../lib/api'
  import { go, type Params } from '../../lib/router.svelte'
  import type { Room } from './api'

  let { params }: { params: Params } = $props()
  let error = $state('')
  $effect(() => {
    get<Room>(`/api/watching/together/${encodeURIComponent(params.code)}`)
      .then((r) => go(`/watch/${r.itemId}?together=${r.code}`, true), (e) => (error = message(e)))
  })
</script>

{#if error}<p class="error" role="alert">{error}</p>{:else}<p class="muted">Joining…</p>{/if}
