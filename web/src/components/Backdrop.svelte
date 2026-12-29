<script lang="ts">
  /**
   * Wide artwork behind a title, fading into the page. ids are tried in order,
   * then a blurred poster stands in.
   */
  let { ids }: { ids: number[] } = $props()
  let tried = $state(0)
  $effect(() => { void ids.join(); tried = 0 })
  const src = $derived(
    tried < ids.length ? `/api/items/${ids[tried]}/image/backdrop` : tried === ids.length ? `/api/items/${ids[0]}/image/poster` : '',
  )
</script>

<div aria-hidden="true">
  {#if src}<img class={{ soft: tried >= ids.length }} {src} alt="" onerror={() => tried++} />{/if}
</div>

<style>
  div { position: absolute; inset: 0; overflow: hidden; z-index: -1; background: var(--panel); }
  img { width: 100%; height: 100%; object-fit: cover; object-position: center 25%; }
  img.soft { filter: blur(32px) saturate(1.2); transform: scale(1.2); opacity: 0.6; }
  div::after { content: ''; position: absolute; inset: 0; background: linear-gradient(to top, var(--bg) 2%, transparent 70%), linear-gradient(to right, color-mix(in srgb, var(--bg) 92%, transparent), color-mix(in srgb, var(--bg) 45%, transparent)); }
</style>
