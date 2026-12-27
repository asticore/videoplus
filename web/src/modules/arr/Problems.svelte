<script lang="ts">
  import { fixAt, type Overview } from './types'
  let { list }: { list: Overview['health'] } = $props()
</script>

{#if list.length}
  <section class="panel">
    <h2>Needs your attention</h2>
    <ul class="list">
      {#each list as p (p.text)}<li><span class="break">{p.text}</span>{#if fixAt[p.link]}<a class="button" href={fixAt[p.link]}>Fix it</a>{/if}</li>{/each}
    </ul>
  </section>
{/if}
