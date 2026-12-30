<script lang="ts">
  import { location } from '../lib/router.svelte'
  import { install } from '../modules/push/install.svelte'

  // Shown on a phone or TV browser outside the Video Plus app. Android gets the app; iPhone and iPad get Add to Home Screen.
  const key = 'getapp-dismissed'
  const ua = navigator.userAgent
  const inApp = ua.includes('VideoPlusAndroid')
  const android = /Android/i.test(ua)
  const apple = /iPhone|iPad|iPod/.test(ua) || (ua.includes('Mac') && navigator.maxTouchPoints > 1)
  const standalone = window.matchMedia('(display-mode: standalone)').matches
  const releases = 'https://github.com/asticore/videoplus/releases/latest'

  let dismissed = $state(false)
  try { dismissed = localStorage.getItem(key) === '1' } catch { /* blocked: shown again next visit */ }
  function dismiss() {
    dismissed = true
    try { localStorage.setItem(key, '1') } catch { /* blocked: shown again next visit */ }
  }

  // The Add to Home Screen hint is left out when the browser already offers an install button.
  const shown = $derived(!dismissed && !inApp && !standalone && !location.path.startsWith('/watch/') && (android || (apple && !install.prompt)))
</script>

{#if shown}
  <aside class="getapp panel" aria-label="Get the app">
    {#if android}
      <p><strong>Get the Video Plus app</strong> for Android and Android TV.</p>
      <a class="button primary" href={releases} target="_blank" rel="noopener">Download</a>
    {:else}
      <p>Add Video Plus to your Home Screen: tap Share, then Add to Home Screen.</p>
    {/if}
    <button class="quiet" onclick={dismiss}>Dismiss</button>
  </aside>
{/if}

<style>
  .getapp { position: fixed; left: 12px; right: 12px; bottom: 12px; z-index: 30; max-width: 560px; margin: 0 auto; display: flex; align-items: center; flex-wrap: wrap; gap: 8px 12px; box-shadow: 0 12px 32px #0008; }
  .getapp p { margin: 0; flex: 1 1 200px; }
</style>
