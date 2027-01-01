<script lang="ts">
  import { api, message } from '../../lib/api'
  import { language } from '../../lib/format'
  import { words, type Kind, type Parsed } from './types'

  let { kinds }: { kinds: Kind[] } = $props()
  let name = $state('')
  let out = $state<Parsed | null>(null)
  let error = $state('')
  async function test(e: SubmitEvent) {
    e.preventDefault()
    error = ''
    out = null
    try { out = await api<Parsed>('POST', '/api/arr/parse', { name: name.trim() }) } catch (e) { error = message(e) }
  }
  const rows = $derived.by((): [string, string][] => {
    if (!out) return []
    const r = out.release
    return ([
      ['Name', `${r.title}${r.year ? ` (${r.year})` : ''}`], ['Seasons', words((r.seasons ?? []).map(String))], ['Episodes', words((r.episodes ?? []).map(String))],
      ['Quality', r.quality.name], ['Languages', words(r.languages.map(language))], ['Release group', r.group], ['Edition', r.edition],
      ['Is for', out.titleId ? `${out.label}, which you follow (${kinds.find((k) => k.id === out!.kind)?.name ?? out.kind})` : 'Nothing you follow'],
      ['Custom formats', out.formats.length ? `${words(out.formats)} (${out.score} points)` : out.titleId ? 'None' : ''],
    ] as [string, string][]).filter(([, v]) => v)
  })
</script>

<form class="row" onsubmit={test}>
  <input class="grow" aria-label="Release name" placeholder="Such as Some.Show.S01E02.1080p.WEB-DL.H264-GROUP" bind:value={name} />
  <button disabled={!name.trim()}>Try it</button>
</form>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if out}<dl>{#each rows as [k, v] (k)}<dt class="muted">{k}</dt><dd class="break">{v}</dd>{/each}</dl>{/if}

<style>
  .grow { flex: 1; min-width: 200px; }
  dl { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 6px 20px; margin: 0; }
  dd { margin: 0; }
</style>
