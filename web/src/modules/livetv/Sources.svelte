<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { when } from '../../lib/format'
  import type { Kind, Source } from './api'

  type Tuner = { address: string; name: string; tuners: number }
  const kinds: { id: Kind; label: string; help: string }[] = [
    { id: 'm3u', label: 'Playlist address (M3U)', help: 'A web address from your provider, or one that someone shared with you.' },
    { id: 'xtream', label: 'Xtream login', help: 'A server address with a user name and password.' },
    { id: 'file', label: 'Playlist file (M3U)', help: 'A .m3u or .m3u8 file on this device.' },
    { id: 'hdhomerun', label: 'Aerial or cable tuner', help: 'An HDHomeRun box on your network, or a program that acts like one.' },
    { id: 'xmltv', label: 'TV guide only (XMLTV)', help: 'An extra guide. It is matched to your channels automatically.' },
  ]
  const empty = { kind: 'm3u' as Kind, name: '', url: '', username: '', password: '', userAgent: '', guideUrl: '', noGuideUrl: false, maxStreams: 0 }

  let list = $state<Source[] | null>(null)
  let form = $state<(typeof empty & { id: number; hasGuide: boolean }) | null>(null)
  let files = $state<FileList | null>(null)
  let tuners = $state<Tuner[] | null>(null)
  let busy = $state(false)
  let error = $state('')

  async function load() { try { list = await get<Source[]>('/api/livetv/sources') } catch (e) { error = message(e) } }
  void load()
  $effect(() => onUpdate((u) => { if (['livetv.channels', 'livetv.guide', 'livetv.check'].includes(u.type)) void load() }))

  function edit(s: Source | null) {
    error = ''
    tuners = files = null
    form = s ? { ...empty, id: s.id, kind: s.kind, name: s.name, username: s.username, userAgent: s.userAgent, maxStreams: s.maxStreams, hasGuide: s.guideUrl } : { ...empty, id: 0, hasGuide: false }
  }
  async function find() {
    busy = true
    error = ''
    try { tuners = await get<Tuner[]>('/api/livetv/tuners') } catch (e) { error = message(e) }
    busy = false
  }
  async function save(e: SubmitEvent) {
    e.preventDefault()
    if (!form) return
    busy = true
    error = ''
    const { id, hasGuide, ...body } = form
    try {
      if (body.kind === 'file' && !id && !files?.length) throw new Error('Choose a playlist file.')
      if (!body.name) body.name = body.kind === 'file' ? (files?.[0].name.replace(/\.m3u8?$/i, '') ?? '') : suggest(body.url)
      let to = id
      if (id) await api('PUT', `/api/livetv/sources/${id}`, body)
      else to = (await api<Source>('POST', '/api/livetv/sources', body)).id
      if (body.kind === 'file' && files?.length) {
        // So a second try does not add it twice.
        form.id = to
        const res = await fetch(`/api/livetv/sources/${to}/file`, { method: 'PUT', body: files[0] })
        if (!res.ok) throw new Error((await res.json().catch(() => null))?.error ?? 'The file could not be uploaded.')
      }
      form = null
      await load()
    } catch (e) { error = message(e) }
    busy = false
  }
  function suggest(url: string) { try { return new URL(url.includes('://') ? url : `http://${url}`).hostname } catch { return 'Live TV' } }
  async function act(method: 'POST' | 'DELETE', path: string) {
    error = ''
    try { await api(method, `/api/livetv/sources/${path}`) } catch (e) { error = message(e) }
    await load()
  }
  const help = $derived(kinds.find((k) => k.id === form?.kind)?.help)
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if form}
  <form class="panel stack" onsubmit={save}>
    <h2>{form.id ? `Change ${form.name}` : 'Add a source'}</h2>
    {#if !form.id}<label>What do you have?<select bind:value={form.kind}>{#each kinds as k (k.id)}<option value={k.id}>{k.label}</option>{/each}</select></label>{/if}
    <p class="muted">{help}</p>
    {#if form.kind === 'hdhomerun' && !form.id}
      <div class="row"><button type="button" disabled={busy} onclick={find}>Search my network</button>{#if tuners && !tuners.length}<span class="muted">No tuners were found. Enter the address instead.</span>{/if}</div>
      {#each tuners ?? [] as t (t.address)}<button type="button" class="pick" onclick={() => { form!.url = t.address; form!.name ||= t.name }}>{t.name} · {t.tuners} tuners · {t.address}</button>{/each}
    {/if}
    {#if form.kind === 'file'}
      <label>File<input type="file" accept=".m3u,.m3u8,audio/x-mpegurl,application/vnd.apple.mpegurl" bind:files /></label>
    {:else}
      <label>{form.kind === 'xtream' ? 'Server address' : 'Address'}<input bind:value={form.url} required={!form.id} autocapitalize="off" spellcheck="false" placeholder={form.id ? 'Leave empty to keep the current one' : form.kind === 'hdhomerun' ? '192.168.1.50' : 'http://'} /></label>
    {/if}
    {#if form.kind === 'xtream'}
      <label>User name<input bind:value={form.username} required autocomplete="off" autocapitalize="off" spellcheck="false" /></label>
      <label>Password<input type="password" bind:value={form.password} required={!form.id} autocomplete="new-password" placeholder={form.id ? 'Leave empty to keep the current one' : ''} /></label>
    {/if}
    <label>Name<input bind:value={form.name} maxlength="100" placeholder="Chosen automatically" /></label>
    {#if form.kind !== 'xmltv'}
      <details>
        <summary>More options</summary>
        <div class="stack">
          <label>Channels at the same time<input type="number" min="0" max="1000" bind:value={form.maxStreams} /><span class="muted">How many your provider allows. 0 uses what the provider says.</span></label>
          {#if form.kind !== 'xtream' && form.kind !== 'hdhomerun'}
            <label>User name, if a shared list asks for your own login<input bind:value={form.username} autocomplete="off" autocapitalize="off" /></label>
            <label>Password<input type="password" bind:value={form.password} autocomplete="new-password" /></label>
          {/if}
          <label>TV guide address (XMLTV)<input bind:value={form.guideUrl} autocapitalize="off" placeholder={form.hasGuide ? 'Leave empty to keep the current one' : 'Only if the source has no guide of its own'} /></label>
          {#if form.hasGuide}<label class="check"><input type="checkbox" bind:checked={form.noGuideUrl} /> Use the source's own guide again</label>{/if}
          <label>User agent<input bind:value={form.userAgent} placeholder="Only if your provider asks for one" /></label>
        </div>
      </details>
    {/if}
    <div class="row"><button class="primary" disabled={busy}>{form.id ? 'Save' : 'Add'}</button><button type="button" class="quiet" onclick={() => (form = null)}>Cancel</button></div>
  </form>
{:else}<div><button class="primary" onclick={() => edit(null)}>Add a source</button></div>{/if}

{#if list && !list.length && !form}<p class="muted">Add your own IPTV subscription, a list someone shared, or an aerial tuner. Video Plus does not come with channels.</p>{/if}
{#each list ?? [] as s (s.id)}
  <section class="panel stack">
    <div>
      <h2>{s.name}</h2>
      <p class="muted break">{kinds.find((k) => k.id === s.kind)?.label}{s.server ? ` · ${s.server}` : ''}</p>
    </div>
    {#if s.error}<p class="error break">{s.error}</p>{/if}
    {#if s.guideError}<p class="error break">TV guide: {s.guideError}</p>{/if}
    {#if s.kind !== 'xmltv'}
      <p>{s.checkedAt ? `${s.channels} channels` : 'Reading the channels…'}{s.skipped ? `, ${s.skipped} movies and episodes left out` : ''}{s.dead ? `, ${s.dead} not working` : ''}.
        {#if s.maxStreams || s.foundMax}{s.inUse} of {s.maxStreams || s.foundMax} connections in use.{/if}
        {#if s.expiresAt}The subscription ends {when(s.expiresAt)}.{/if}</p>
      {#if s.pickGroups}<p>This is a large list, so its groups start hidden. <a class="link" href="/livetv/edit">Choose the groups you want</a>.</p>{/if}
    {/if}
    <p class="muted">{s.guideAt ? `Guide updated ${when(s.guideAt)}` : 'No TV guide yet'}{s.checkedAt ? ` · Read ${when(s.checkedAt)}` : ''}</p>
    {#if s.checking}<p role="status">Checking channels: {s.checking.done} of {s.checking.total} <progress max={s.checking.total || 1} value={s.checking.done}></progress></p>{/if}
    <div class="row">
      <button onclick={() => act('POST', `${s.id}/refresh`)} disabled={s.kind === 'file' && !s.checkedAt}>Refresh</button>
      {#if s.kind !== 'xmltv'}
        {#if s.checking}<button onclick={() => act('DELETE', `${s.id}/check`)}>Stop checking</button>{:else}<button onclick={() => act('POST', `${s.id}/check`)}>Find channels that do not work</button>{/if}
      {/if}
      <button onclick={() => edit(s)}>Change</button>
      <button class="quiet danger" onclick={() => { if (confirm(`Remove ${s.name} and its channels? Recordings stay.`)) void act('DELETE', String(s.id)) }}>Remove</button>
    </div>
  </section>
{/each}

<style>
  details .stack { padding-top: 12px; }
  summary { cursor: pointer; min-height: 32px; }
  .pick { justify-content: flex-start; white-space: normal; text-align: left; }
  .link { text-decoration: underline; }
  input[type='file'] { padding: 9px 12px; }
</style>
