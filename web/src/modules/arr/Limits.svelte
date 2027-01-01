<script lang="ts">
  import type { Speed } from './types'

  // Two speed limits, typed in megabytes per second. Empty is no limit.
  let { value = $bindable(), down = 'Fastest download', up = 'Fastest upload', upload = true }: { value: Speed; down?: string; up?: string; upload?: boolean } = $props()
  const show = (n: number) => (n ? String(n / 1e6) : '')
  const read = (s: string) => Math.max(0, Math.round((Number(s) || 0) * 1e6))
</script>

<label>{down}, in MB a second. Empty for no limit<input type="number" min="0" step="any" value={show(value.down)} onchange={(e) => (value.down = read(e.currentTarget.value))} /></label>
{#if upload}<label>{up}, in MB a second. Empty for no limit<input type="number" min="0" step="any" value={show(value.up)} onchange={(e) => (value.up = read(e.currentTarget.value))} /></label>{/if}
