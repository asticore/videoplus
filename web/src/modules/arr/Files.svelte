<script lang="ts">
  import { api, message } from '../../lib/api'
  import { bytes, duration, language, when } from '../../lib/format'
  import { code, split, type File, type Kind, type Unit } from './types'

  /** The files of a title, to correct what is known about them, to say which episodes they are, and to delete them. */
  let { units, kind, changed }: { units: Unit[]; kind: Kind; changed: () => unknown } = $props()

  let chosen = $state<number[]>([])
  let busy = $state(false)
  let error = $state('')
  let said = $state('')
  let open = $state('')
  let edit = $state({ quality: '', proper: '', languages: '', group: '', edition: '' })
  // What each file holds, while a person changes it.
  let places = $state<Record<number, number[]> | null>(null)

  const rows = $derived.by(() => {
    const out: { file: File; units: Unit[] }[] = []
    for (const u of units) {
      if (!u.file) continue
      const row = out.find((x) => x.file.id === u.file!.id)
      if (row) row.units.push(u)
      else out.push({ file: u.file, units: [u] })
    }
    return out
  })
  const name = (u: Unit) => (kind.unit === 'episode' ? `${code(u)} ${u.title}` : u.title)
  const picked = $derived(rows.filter((r) => chosen.includes(r.file.id)))
  const media = (f: File) => {
    const m = f.media
    return [m.resolution ? `${m.resolution}p` : '', m.video?.toUpperCase(), m.hdr?.join(' '), m.audio?.toUpperCase(), m.channels, m.languages?.length ? `sound ${m.languages.map(language).join(', ')}` : '', m.subtitles?.length ? `subtitles ${m.subtitles.map(language).join(', ')}` : '', m.duration ? duration(m.duration) : ''].filter(Boolean).join(' · ')
  }

  async function run(fn: () => Promise<unknown>, text: string) {
    busy = true
    error = said = ''
    try { await fn(); said = text; open = ''; places = null; chosen = []; await changed() } catch (e) { error = message(e) }
    busy = false
  }
  function save(e: SubmitEvent) {
    e.preventDefault()
    const body: Record<string, unknown> = { ids: chosen }
    if (edit.quality) body.quality = edit.quality
    if (edit.proper) body.proper = edit.proper === 'yes'
    if (edit.languages.trim()) body.languages = split(edit.languages.toLowerCase())
    if (edit.group.trim()) body.group = edit.group
    if (edit.edition.trim()) body.edition = edit.edition === '-' ? '' : edit.edition
    void run(() => api('PUT', '/api/arr/files', body), 'Changed.').then(() => (edit = { quality: '', proper: '', languages: '', group: '', edition: '' }))
  }
  const place = () => run(() => api('PUT', '/api/arr/files/units', { files: rows.filter((r) => places![r.file.id].join() !== r.units.map((u) => u.id).join()).map((r) => ({ id: r.file.id, units: places![r.file.id] })) }), 'Changed. Rename the files to give them the right names.')
</script>

<div class="stack">
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}
  <div class="row">
    <button class="quiet" onclick={() => (chosen = chosen.length === rows.length ? [] : rows.map((r) => r.file.id))}>{chosen.length === rows.length ? 'Select none' : 'Select all'}</button>
    <button disabled={!chosen.length || busy} aria-expanded={open === 'edit'} onclick={() => (open = open === 'edit' ? '' : 'edit')}>Correct the details</button>
    {#if !kind.single}
      {#if places}<button class="primary" disabled={busy} onclick={place}>Save which is which</button><button class="quiet" onclick={() => (places = null)}>Cancel</button>
      {:else}<button onclick={() => (places = Object.fromEntries(rows.map((r) => [r.file.id, r.units.map((u) => u.id)])))}>Change which {kind.unit} it is</button>{/if}
    {/if}
    <button class="danger" disabled={!chosen.length || busy} aria-expanded={open === 'delete'} onclick={() => (open = open === 'delete' ? '' : 'delete')}>Delete</button>
  </div>
  {#if open === 'edit' && chosen.length}
    <form class="stack" onsubmit={save}>
      <div class="pair">
        <label>Quality<select bind:value={edit.quality}><option value="">No change</option>{#each [...kind.qualities].reverse() as q (q.name)}<option value={q.name}>{q.name}</option>{/each}</select></label>
        <label>Corrected version (proper)<select bind:value={edit.proper}><option value="">No change</option><option value="yes">Yes</option><option value="no">No</option></select></label>
        <label>Languages, as codes<input bind:value={edit.languages} placeholder="No change, or en, fr" /></label>
        <label>Release group<input bind:value={edit.group} placeholder="No change" /></label>
        {#if kind.single}<label>Edition<input bind:value={edit.edition} placeholder="No change, or - for none" /></label>{/if}
      </div>
      <div><button class="primary" disabled={busy}>Change {chosen.length} {chosen.length === 1 ? 'file' : 'files'}</button></div>
    </form>
  {:else if open === 'delete' && picked.length}
    <div class="row" role="alert">
      <span>Move {picked.length} {picked.length === 1 ? 'file' : 'files'}, {bytes(picked.reduce((n, r) => n + r.file.size, 0))}, to the recycle bin?</span>
      <button class="danger" disabled={busy} onclick={() => run(() => api('POST', '/api/arr/files/delete', { ids: chosen }), 'Moved to the recycle bin.')}>Move them</button><button class="quiet" onclick={() => (open = '')}>Cancel</button>
    </div>
  {/if}
  <ul class="list">
    {#each rows as r (r.file.id)}
      <li>
        <input type="checkbox" value={r.file.id} bind:group={chosen} aria-label="Select {r.file.rel}" />
        <div class="grow">
          {#if !kind.single}<strong>{r.units.map(name).join(', ')}</strong>{/if}
          <span class="break">{r.file.rel}</span>
          <small class="muted">{[`${r.file.quality}${r.file.revision > 1 ? ' Proper' : ''}`, bytes(r.file.size), r.file.languages.map(language).join(', '), r.file.group, r.file.edition, r.file.formats.length ? `${r.file.formats.join(', ')} (${r.file.score})` : '', `added ${when(r.file.addedAt)}`].filter(Boolean).join(' · ')}</small>
          {#if media(r.file)}<small class="muted">{media(r.file)}</small>{/if}
          {#if places}<select multiple size="5" aria-label="What {r.file.rel} holds" bind:value={places[r.file.id]}>{#each units as u (u.id)}<option value={u.id}>{name(u)}</option>{/each}</select>{/if}
        </div>
      </li>
    {/each}
  </ul>
</div>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 16px; align-items: end; }
  select[multiple] { height: auto; padding: 8px; }
</style>
