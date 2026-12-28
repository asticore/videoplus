<script lang="ts">
  let { src, name, size = 56 }: { src: string; name: string; size?: number } = $props()
  let broken = $state('')
</script>

<span class="logo" style:width="{size}px" aria-hidden="true">
  {#if src && broken !== src}<img {src} alt="" loading="lazy" onerror={() => (broken = src)} />{:else}{name.replace(/^\W*\w{2,3}\s*[:|]\s*/, '').slice(0, 3)}{/if}
</span>

<style>
  .logo { flex: none; aspect-ratio: 4 / 3; display: grid; place-items: center; overflow: hidden; border-radius: 8px; background: #2c292e; color: #c9c1c7; font-size: 0.8rem; font-weight: 600; }
  img { width: 100%; height: 100%; object-fit: contain; padding: 4px; }
</style>
