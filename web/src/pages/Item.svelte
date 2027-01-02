<script lang="ts">
  import EditDetails from '../components/EditDetails.svelte'
  import Pictures from '../components/Pictures.svelte'
  import RenameFiles from '../components/RenameFiles.svelte'
  import Backdrop from '../components/Backdrop.svelte'
  import Card from '../components/Card.svelte'
  import { api, get, message, type ItemDetail } from '../lib/api'
  import { app, isOn } from '../lib/app.svelte'
  import { bytes, duration, language } from '../lib/format'
  import { download, inApp } from '../lib/native'
  import type { Params } from '../lib/router.svelte'
  import Tracks from '../modules/dubbing/Tracks.svelte'
  import FixMatch from '../modules/metadata/FixMatch.svelte'
  import Actions from '../modules/watching/Actions.svelte'

  let { params }: { params: Params } = $props()
  let item = $state<ItemDetail | null>(null)
  let error = $state('')
  let noArt = $state(false)
  let scores = $state({ rottenTomatoes: '', imdb: '' })
  $effect(() => {
    scores = { rottenTomatoes: '', imdb: '' }
    if (isOn('metadata')) void get<typeof scores>(`/api/metadata/scores/${params.id}`).then((s) => (scores = s), () => {})
  })
  let tool = $state<'' | 'edit' | 'rename' | 'match' | 'picture' | 'audio'>('')
  $effect(() => { void params.id; tool = '' })
  const close = () => { tool = ''; void load() }
  const load = () => get<ItemDetail>(`/api/items/${params.id}`).then((i) => (item = i), (e) => (error = message(e)))
  $effect(() => { void load() })

  const cast = $derived(item?.people.filter((p) => p.role === 'actor') ?? [])
  const credits = $derived(([['Director', 'director'], ['Writer', 'writer'], ['Producer', 'producer']] as const)
    .map(([name, role]) => [name, item?.people.filter((p) => p.role === role).slice(0, 6) ?? []] as const).filter(([, l]) => l.length))
  const top = $derived(item?.ancestors[0]?.type ?? item?.type)
  /** Everything else in this library with that person or studio. */
  const by = (field: string, value: string) => `/library/${item!.libraryId}?rules=${encodeURIComponent(JSON.stringify({ rules: [{ field: field.toLowerCase(), op: 'is', value }] }))}`

  const watched = $derived(item ? (item.playable ? item.completed : item.children.length > 0 && item.children.every((c) => c.completed)) : false)
  async function mark(completed: boolean) {
    try { await api('PUT', `/api/items/${params.id}/watched`, { completed }); await load() } catch (e) { error = message(e) }
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if item}
  <article>
    {#key item.id}<Backdrop ids={[item.id, ...item.ancestors.map((a) => a.id).reverse()]} />{/key}
    {#if !noArt}<img class={{ wide: item.type === 'episode' }} src="/api/items/{item.id}/image/poster" alt="" onerror={() => (noArt = true)} />{/if}
    <div class="stack">
      {#if item.ancestors.length}
        <p class="muted">{#each item.ancestors as a, i (a.id)}{i ? ' / ' : ''}<a class="up" href="/item/{a.id}">{a.title}</a>{/each}</p>
      {/if}
      <h1>{item.title}</h1>
      <p class="muted">
        {[item.type === 'episode' ? `Season ${item.season}, episode ${item.number}` : item.year || '', item.durationMs ? duration(item.durationMs) : '', item.rating, item.genres.join(', ')].filter(Boolean).join(' · ')}
      </p>
      {#if scores.rottenTomatoes || scores.imdb}
        <p>{[scores.rottenTomatoes && `Rotten Tomatoes ${scores.rottenTomatoes}`, scores.imdb && `IMDb ${scores.imdb}`].filter(Boolean).join(' · ')}</p>
      {/if}
      <div class="row">
        {#if item.playable}<a class="button primary" href="/watch/{item.id}">{item.position ? 'Resume' : 'Play'}</a>{/if}
        {#if item.playable && inApp && !app.user?.limits.noDownloads}<button onclick={() => download(item!.id)}>Download</button>{/if}
        <button onclick={() => mark(!watched)}>{watched ? 'Mark as not watched' : 'Mark as watched'}</button>
        {#if item.playable && isOn('sharing') && (app.user?.role === 'admin' || app.user?.role === 'member')}<a class="button" href="/sharing?item={item.id}">Share</a>{/if}
        {#if app.user?.role === 'admin'}
          <button onclick={() => (tool = 'edit')}>Edit details</button>
          <button onclick={() => (tool = 'rename')}>Rename files</button>
          <button onclick={() => (tool = 'picture')}>Choose picture</button>
          {#if item.playable && isOn('dubbing') && item.files.some((f) => f.probe.video)}<button onclick={() => (tool = 'audio')}>Audio tracks</button>{/if}
          {#if isOn('arr') && (item.type === 'movie' || item.type === 'show')}<a class="button" href="/arr/add?term={encodeURIComponent(item.title)}">Find downloads</a>{/if}
          {#if isOn('youtube')}<a class="button" href="/youtube?search={encodeURIComponent(`${item.title} ${item.year || ''}`.trim())}">Find on YouTube</a>{/if}
          {#if isOn('metadata') && (item.type === 'movie' || item.type === 'show')}<button onclick={() => (tool = 'match')}>Fix match</button>{/if}
        {/if}
      </div>
      {#key item.id}
        {#if tool === 'edit'}<EditDetails {item} done={close} />
        {:else if tool === 'rename'}<RenameFiles id={item.id} movie={item.type === 'movie' ? item : undefined} done={close} />
        {:else if tool === 'picture'}<Pictures {item} done={() => location.reload()} />
        {:else if tool === 'audio'}<Tracks {item} done={close} />
        {:else if tool === 'match'}<section class="panel stack"><h2>Fix match</h2><FixMatch title={item} done={close} /></section>{/if}
      {/key}
      {#if isOn('watching')}{#key item.id}<Actions {item} />{/key}{/if}
      {#if item.originalTitle && item.originalTitle !== item.title}<p class="muted">Original title: {item.originalTitle}</p>{/if}
      {#if item.tagline}<p class="tagline">{item.tagline}</p>{/if}
      {#if item.overview}<p class="overview">{item.overview}</p>{/if}
      {#if item.collections.length}
        <p class="muted">Series: {#each item.collections as c, i (c)}{i ? ', ' : ''}<a class="up" href="/search?collection={encodeURIComponent(c)}">{c}</a>{/each}</p>
      {/if}
      {#each credits as [name, people] (name)}
        <p class="muted">{name}: {#each people as p, i (i)}{i ? ', ' : ''}<a class="up" href={by(name, p.name)}>{p.name}</a>{/each}</p>
      {/each}
      {#if item.studios.length}<p class="muted">{top === 'show' ? 'Network' : 'Studio'}: {#each item.studios as s, i (s)}{i ? ', ' : ''}<a class="up" href={by('studio', s)}>{s}</a>{/each}</p>{/if}
      {#if item.tags.length}
        <p class="muted">Tags: {#each item.tags as t, i (t)}{i ? ', ' : ''}<a class="up" href="/search?tag={encodeURIComponent(t)}">{t}</a>{/each}</p>
      {/if}
      {#each item.files as f (f.id)}
        <p class="muted break small">
          {f.name}<br />
          {[bytes(f.size), f.probe.video && `${f.probe.video.height}p ${f.probe.video.codec}${f.probe.video.hdr ? ' HDR' : ''}`, [...new Set(f.probe.audio.map((a) => language(a.language)).filter(Boolean))].join(', ')].filter(Boolean).join(' · ')}
        </p>
      {/each}
    </div>
  </article>
  {#if cast.length}
    <h2>Cast</h2>
    <ul class="cast">{#each cast as p, i (i)}<li><a href={by('actor', p.name)}><strong>{p.name}</strong><span class="muted">{p.character}</span></a></li>{/each}</ul>
  {/if}
  {#if item.children.length}
    <section class={['grid', { episodes: item.type === 'season' }]}>{#each item.children as c (c.id)}<Card item={c} />{/each}</section>
  {/if}
{/if}

<style>
  article { position: relative; isolation: isolate; display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 32px; margin: -28px calc(var(--side) * -1) 32px; padding: clamp(32px, 14vh, 160px) var(--side) 24px; align-items: start; }
  article:not(:has(> img)) { grid-template-columns: minmax(0, 1fr); }
  img { width: clamp(140px, 22vw, 280px); border-radius: 14px; background: var(--raised); box-shadow: 0 16px 48px #0009; }
  img.wide { width: clamp(200px, 34vw, 460px); }
  h1 { font-size: clamp(1.75rem, 4vw, 3rem); }
  .up { text-decoration: underline; text-underline-offset: 3px; }
  .overview { max-width: 68ch; font-size: 1.05rem; }
  .small { font-size: 0.875rem; }
  .tagline { font-style: italic; }
  .cast { list-style: none; margin: 12px 0 32px; padding: 0 0 8px; display: flex; gap: 10px; overflow-x: auto; }
  .cast a { display: grid; width: 150px; padding: 10px 14px; border-radius: var(--radius); background: var(--panel); }
  .cast a:hover { background: var(--raised); }
  .cast a > * { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 0.9rem; }
  .episodes { grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); }
  @media (max-width: 640px) { article { grid-template-columns: minmax(0, 1fr); gap: 20px; } }
</style>
