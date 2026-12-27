<script lang="ts">
  import type { Condition, Step } from './types'

  let { steps = $bindable() }: { steps: Step[] } = $props()

  type Field = { label: string; number?: boolean; values?: [string, string][] }
  const formats: [string, string][] = [['h264', 'H.264'], ['hevc', 'HEVC'], ['av1', 'AV1'], ['mpeg2video', 'MPEG-2'], ['mpeg4', 'MPEG-4 (DivX, Xvid)'], ['vc1', 'VC-1'], ['vp9', 'VP9']]
  const fields: Record<string, Field> = {
    codec: { label: 'Video format', values: formats },
    height: { label: 'Picture height', number: true },
    sizeGB: { label: 'File size in GB', number: true },
    gbPerHour: { label: 'GB per hour', number: true },
    minutes: { label: 'Length in minutes', number: true },
    hdr: { label: 'HDR', values: [['yes', 'Yes'], ['no', 'No']] },
    container: { label: 'File type', values: [['mkv', 'MKV'], ['mp4', 'MP4'], ['avi', 'AVI'], ['mpegts', 'TS'], ['webm', 'WebM']] },
    audioCodec: { label: 'Sound format', values: [['aac', 'AAC'], ['ac3', 'Dolby Digital'], ['eac3', 'Dolby Digital Plus'], ['truehd', 'Dolby TrueHD'], ['dts', 'DTS'], ['flac', 'FLAC'], ['opus', 'Opus'], ['mp3', 'MP3']] },
    channels: { label: 'Sound channels', number: true },
    name: { label: 'File or folder name' },
  }
  const actions: Record<string, Field> = {
    skip: { label: 'Leave the file alone' },
    codec: { label: 'Set video format to', values: [['hevc', 'HEVC'], ['av1', 'AV1'], ['h264', 'H.264'], ['copy', 'Leave as it is']] },
    quality: { label: 'Set quality to', values: [['high', 'High'], ['balanced', 'Balanced'], ['small', 'Lower']] },
    maxHeight: { label: 'Set largest picture height to', number: true },
    maxGBPerHour: { label: 'Set size limit in GB per hour to', number: true },
    hdr: { label: 'Set HDR to', values: [['skip', 'Leave alone'], ['keep', 'Keep HDR'], ['sdr', 'Normal colour']] },
    audio: { label: 'Set sound to', values: [['keep', 'Keep'], ['aac', 'AAC'], ['opus', 'Opus']] },
    maxChannels: { label: 'Set most sound channels to', number: true },
    container: { label: 'Set file type to', values: [['any', 'Keep MKV and MP4'], ['mkv', 'MKV'], ['mp4', 'MP4']] },
  }
  const ops = (f: string): [string, string][] => fields[f].number ? [['over', 'is over'], ['under', 'is under'], ['is', 'is exactly']] : f === 'name' ? [['contains', 'contains'], ['is', 'is exactly']] : [['is', 'is'], ['not', 'is not']]
  const first = (f: Field) => f.values?.[0][0] ?? ''

  function setField(c: Condition, f: string) { c.field = f; c.op = ops(f)[0][0]; c.value = first(fields[f]) }
  function setAction(s: Step, a: string) { s.do = a; s.value = first(actions[a]) }
  const condition = (): Condition => ({ field: 'codec', op: 'is', value: 'h264' })
  function move(i: number, by: number) { const [s] = steps.splice(i, 1); steps.splice(i + by, 0, s) }
</script>

{#snippet value(f: Field, label: string, now: string, set: (v: string) => void)}
  {#if f.values}<select aria-label={label} value={now} onchange={(e) => set(e.currentTarget.value)}>{#each f.values as [v, l] (v)}<option value={v}>{l}</option>{/each}</select>
  {:else}<input aria-label={label} type={f.number ? 'number' : 'text'} min="0" step="any" value={now} oninput={(e) => set(e.currentTarget.value)} />{/if}
{/snippet}

<section class="stack" aria-label="Flow">
  <div><h3>Flow</h3><p class="muted">Treat some files differently. Steps run from top to bottom, and a later step can change what an earlier one set.</p></div>
  {#each steps as s, i (s)}
    <div class="step stack" role="group" aria-label="Step {i + 1}">
      {#each s.when as c, n (c)}
        <div class="line">
          <span class="word">{n ? 'and' : 'If'}</span>
          <select aria-label="What to look at" value={c.field} onchange={(e) => setField(c, e.currentTarget.value)}>{#each Object.entries(fields) as [id, f] (id)}<option value={id}>{f.label}</option>{/each}</select>
          <select aria-label="How to compare" bind:value={c.op}>{#each ops(c.field) as [v, l] (v)}<option value={v}>{l}</option>{/each}</select>
          {@render value(fields[c.field], 'Value', c.value, (v) => (c.value = v))}
          <button type="button" class="quiet" aria-label="Remove this condition" onclick={() => s.when.splice(n, 1)}>✕</button>
        </div>
      {:else}<p class="muted">For every file</p>{/each}
      <div class="line">
        <span class="word">then</span>
        <select aria-label="What to do" value={s.do} onchange={(e) => setAction(s, e.currentTarget.value)}>{#each Object.entries(actions) as [id, a] (id)}<option value={id}>{a.label}</option>{/each}</select>
        {#if s.do !== 'skip'}{@render value(actions[s.do], 'New value', s.value, (v) => (s.value = v))}{/if}
      </div>
      <div class="row">
        <button type="button" onclick={() => s.when.push(condition())}>Add a condition</button>
        {#if i > 0}<button type="button" class="quiet" onclick={() => move(i, -1)}>Move up</button>{/if}
        {#if i < steps.length - 1}<button type="button" class="quiet" onclick={() => move(i, 1)}>Move down</button>{/if}
        <button type="button" class="quiet danger" onclick={() => steps.splice(i, 1)}>Remove step</button>
      </div>
    </div>
  {/each}
  <div><button type="button" onclick={() => steps.push({ when: [condition()], do: 'skip', value: '' })}>Add a step</button></div>
</section>

<style>
  h3 { font-size: 1rem; }
  .step { border: 1px solid var(--line); border-radius: var(--radius); padding: 14px; gap: 10px; }
  .line { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
  .line :global(select), .line :global(input) { flex: 1 1 130px; width: auto; min-width: 0; }
  .word { flex: 0 0 34px; color: var(--muted); }
</style>
