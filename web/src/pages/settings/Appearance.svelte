<script lang="ts">
  import { readTheme, saveTheme, type Theme } from '../../lib/theme'

  const colours = [
    { name: 'Orange', value: '' },
    { name: 'Blue', value: '#2f6fed' },
    { name: 'Green', value: '#1f8a55' },
    { name: 'Purple', value: '#7c4ddb' },
    { name: 'Pink', value: '#d6336c' },
    { name: 'Gold', value: '#e5a00d' },
  ]
  let theme = $state(readTheme())
  function set(change: Partial<Theme>) {
    theme = { ...theme, ...change }
    saveTheme(theme)
  }
</script>

<section class="panel stack">
  <h2>Appearance</h2>
  <p class="muted">Applies to this device.</p>
  <label>Theme
    <select value={theme.mode} onchange={(e) => set({ mode: e.currentTarget.value as Theme['mode'] })}>
      <option value="">Same as the device</option>
      <option value="dark">Dark</option>
      <option value="light">Light</option>
    </select>
  </label>
  <div class="row" role="group" aria-label="Accent colour">
    {#each colours as c (c.name)}
      <button type="button" aria-pressed={theme.accent === c.value} class={{ primary: theme.accent === c.value }} onclick={() => set({ accent: c.value })}>
        <span class="dot" style:background={c.value || '#e8603f'}></span>{c.name}
      </button>
    {/each}
  </div>
  <label class="check"><input type="color" value={theme.accent || '#e8603f'} onchange={(e) => set({ accent: e.currentTarget.value })} />My own colour</label>
</section>

<style>
  input[type=color] { width: 56px; padding: 4px; }
  .dot { width: 12px; height: 12px; border-radius: 50%; border: 1px solid var(--line); display: inline-block; margin-right: 6px; }
</style>
