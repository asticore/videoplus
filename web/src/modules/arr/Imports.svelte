<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import type { Kind, NamingPreview, Overview, Settings } from './types'

  let s = $state<Settings | null>(null)
  let kinds = $state<Kind[]>([])
  let previews = $state<Record<string, NamingPreview>>({})
  let error = $state('')
  let said = $state('')
  let busy = $state(false)

  Promise.all([get<Settings>('/api/arr/settings'), get<Overview>('/api/arr/overview')]).then(([a, o]) => {
    s = a
    kinds = o.kinds.filter((k) => a.naming[k.id])
  }, (e) => (error = message(e)))

  // The example follows what is typed, a moment later.
  $effect(() => {
    if (!s) return
    const now = kinds.map((k) => ({ kind: k.id, naming: $state.snapshot(s!.naming[k.id]) }))
    const t = setTimeout(() => {
      for (const n of now) api<NamingPreview>('POST', '/api/arr/naming/preview', n).then((p) => (previews[n.kind] = p), () => {})
    }, 250)
    return () => clearTimeout(t)
  })
  const tokens = (k: Kind) => [
    ...(k.unit === 'episode' ? ['{Series Title}', '{Series TitleYear}', '{season:00}', '{episode:00}', '{absolute:000}', '{Air-Date}', '{Episode Title}'] : k.id === 'movies' ? ['{Movie Title}', '{Movie TitleThe}', '{Movie Collection}'] : ['{Title}', '{Unit Title}']),
    '{Release Year}', '{Quality Full}', '{Quality Title}', '{MediaInfo Simple}', '{MediaInfo VideoCodec}', '{MediaInfo AudioCodec}', '{MediaInfo AudioChannels}', '{MediaInfo VideoDynamicRangeType}', '{MediaInfo AudioLanguages}',
    '{Edition Tags}', '{Custom Formats}', '{-Release Group}', '{Original Title}', '{TmdbId}', '{ImdbId}', ...(k.unit === 'episode' ? ['{TvdbId}'] : []),
  ]
  async function save(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = said = ''
    try { s = await api<Settings>('PUT', '/api/arr/settings', s); said = 'Saved.' } catch (e) { error = message(e) }
    busy = false
  }
</script>

{#if s}
  <form class="stack" onsubmit={save} oninput={() => (said = '')}>
    <section class="panel stack">
      <h2>Movie and show details</h2>
      <label>TMDB key. Free, from your account page at themoviedb.org<input type="password" autocomplete="off" bind:value={s.tmdb} /></label>
      <p class="muted">Leave it empty to use the key from the details settings.</p>
      <label>Country, for release dates and age ratings<input bind:value={s.region} maxlength="2" size="2" placeholder="US" /></label>
    </section>

    <section class="panel stack">
      <h2>Searching</h2>
      <label>Check for new releases every so many minutes, 0 for never<input type="number" min="0" max="1440" bind:value={s.rssMinutes} /></label>
      <label class="check"><input type="checkbox" bind:checked={s.retry} />Look for another release when a download fails</label>
      <label class="check"><input type="checkbox" bind:checked={s.propers} />Replace a file with a corrected version of the same quality</label>
      <label class="check"><input type="checkbox" bind:checked={s.hardcoded} />Allow subtitles that are part of the picture</label>
      <label class="check"><input type="checkbox" bind:checked={s.beforeOut} />Allow releases that appear before the official date. These are often fake</label>
      <div class="pair">
        <label>Give up on a stuck download after so many hours, 0 for never<input type="number" min="0" bind:value={s.stalledHours} /></label>
        <label>Largest download in GB, 0 for no limit<input type="number" min="0" bind:value={s.maxSizeGb} /></label>
        <label>Oldest Usenet release in days, 0 for no limit<input type="number" min="0" bind:value={s.maxAgeDays} /></label>
      </div>
    </section>

    <section class="panel stack">
      <h2>Adding to the library</h2>
      <label class="check"><input type="checkbox" bind:checked={s.hardlinks} />Share the file with the torrent program instead of copying it. This takes no extra space when both folders are on one disk</label>
      <label class="check"><input type="checkbox" bind:checked={s.nfo} />Save details and pictures next to the files, for other programs</label>
      <label class="check"><input type="checkbox" bind:checked={s.unmonitor} />Stop following what I delete from the disk myself</label>
      <div class="pair">
        <label>Stop when fewer GB than this are free<input type="number" min="0" bind:value={s.minFreeGb} /></label>
        <label>Other files to bring along<input bind:value={s.extras} placeholder="srt,ass" /></label>
        <label>Permissions of files, empty leaves them<input bind:value={s.fileMode} placeholder="0644" /></label>
        <label>Permissions of folders<input bind:value={s.folderMode} placeholder="0755" /></label>
      </div>
    </section>

    <section class="panel stack">
      <h2>Names</h2>
      <label class="check"><input type="checkbox" bind:checked={s.rename} />Give files a clear name. Otherwise they keep the name of the download</label>
      {#each kinds as k (k.id)}
        {const p = $derived(previews[k.id])}
        <details>
          <summary><h3>{k.name}</h3><small class="muted break">{p ? p.error || [p.folder, !k.single && p.season, p.file].filter(Boolean).join(' / ') : ''}</small></summary>
          <div class="stack">
            <label>Folder<input bind:value={s.naming[k.id].folder} /></label>
            {#if !k.single}<label>Folder for {k.unit === 'episode' ? 'a season' : `one ${k.unit}`}<input bind:value={s.naming[k.id].season} /></label>{/if}
            {#if k.unit === 'episode'}<label>Folder for specials<input bind:value={s.naming[k.id].specials} placeholder="Specials" /></label>{/if}
            <label>File<input bind:value={s.naming[k.id].file} /></label>
            {#if k.unit === 'episode'}
              <label>File of a daily show<input bind:value={s.naming[k.id].daily} /></label>
              {#if p?.daily}<small class="muted break">{p.daily}</small>{/if}
              <label>File of an anime show<input bind:value={s.naming[k.id].anime} /></label>
              {#if p?.anime}<small class="muted break">{p.anime}</small>{/if}
              <label>File with several episodes<select bind:value={s.naming[k.id].several}><option value="">S01E01-E03</option><option value="short">S01E01-03</option><option value="repeat">S01E01E02E03</option><option value="each">S01E01-E02-E03</option></select></label>
              {#if p?.several}<small class="muted break">{p.several}</small>{/if}
            {/if}
            <label>A colon in a name becomes<select bind:value={s.naming[k.id].colon}><option value="">A dash, with spaces where they fit</option><option value="dash">A dash, as in Name- Part</option><option value="spacedash">A dash with spaces</option><option value="space">A space</option><option value="none">Nothing</option><option value="ratio">A sign that looks like a colon</option></select></label>
            <label class="check"><input type="checkbox" bind:checked={s.naming[k.id].strip} />Leave out other characters that file names can't hold, in place of writing something like them</label>
            <p class="muted">Words in braces are filled in. The names of Radarr and Sonarr work too. Press one to add it to the file name.</p>
            <div class="tokens">{#each tokens(k) as t (t)}<button type="button" class="quiet" onclick={() => (s!.naming[k.id].file += ` ${t}`)}>{t}</button>{/each}</div>
          </div>
        </details>
      {/each}
    </section>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="row"><button class="primary" disabled={busy}>Save</button>{#if said}<span role="status">{said}</span>{/if}</div>
  </form>
{:else if error}<p class="error" role="alert">{error}</p>{/if}

<style>
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 16px; align-items: end; }
  .tokens { display: flex; flex-wrap: wrap; }
  .tokens button { font-size: 0.85rem; padding: 0 10px; }
  h3 { font-size: 1rem; }
  summary { cursor: pointer; padding: 10px 0; display: grid; gap: 4px; }
</style>
