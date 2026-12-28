<script lang="ts">
  import { app } from '../../lib/app.svelte'
  let { filtered = false }: { filtered?: boolean } = $props()
</script>

<section class="panel stack">
  {#if filtered}<p>No channels match that.</p>
  {:else if app.user?.role === 'admin'}
    <h2>No channels yet</h2>
    <p class="muted">Add an IPTV address, a channel list file or an aerial tuner. If you have added one, it may still be loading, or its groups may be hidden.</p>
    <div class="row"><a class="button primary" href="/settings/livetv">Add a source</a><a class="button" href="/livetv/edit">Choose groups</a></div>
  {:else}<p>There are no channels for you yet. Ask the person who manages this server.</p>{/if}
</section>
