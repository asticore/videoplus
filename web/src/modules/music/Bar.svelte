<script lang="ts">
  import { get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { clock } from '../../lib/format'
  import { links, location } from '../../lib/router.svelte'
  import type { Lyrics } from './api'
  import Cover from './Cover.svelte'
  import { lastWhere, player } from './player.svelte'

  let open = $state<'' | 'lyrics' | 'queue'>('')
  let lyrics = $state<Lyrics | null>(null)
  let problem = $state('')
  let dragging = $state<number | null>(null)
  let height = $state(0)
  const song = $derived(player.song)
  const shown = $derived(!!song && !location.path.startsWith('/watch/'))
  const next = $derived(player.queue.slice(player.index + 1, player.index + 101))
  const line = $derived(lyrics?.timed ? lastWhere(lyrics.lines, (l) => l.at <= player.position * 1000 + 150) : -1)

  $effect(() => { if (!app.user && player.queue.length) player.stop() })
  $effect(() => {
    document.body.style.paddingBottom = shown ? `${height}px` : ''
    return () => { document.body.style.paddingBottom = '' }
  })
  const id = $derived(open === 'lyrics' ? song?.id : undefined)
  $effect(() => {
    const now = id
    lyrics = null
    problem = ''
    if (!now) return
    get<Lyrics>(`/api/music/songs/${now}/lyrics`).then((l) => { if (now === id) lyrics = l }, (e) => { if (now === id) problem = message(e) })
  })

  function follow(node: HTMLElement) {
    $effect(() => {
      const el = node.querySelectorAll('li')[line]
      const calm = matchMedia('(prefers-reduced-motion: reduce)').matches
      if (el) node.scrollTo({ top: el.offsetTop - node.clientHeight / 2 + el.clientHeight / 2, behavior: calm ? 'instant' : 'smooth' })
    })
  }
  const toggle = (what: 'lyrics' | 'queue') => (open = open === what ? '' : what)
  const repeats = { off: 'Repeat is off', all: 'Repeating the queue', one: 'Repeating this song' }
</script>

{#snippet icon(d: string)}<svg viewBox="0 0 24 24" width="22" height="22" fill="currentColor" aria-hidden="true"><path {d} /></svg>{/snippet}

{#if song && shown}
  <section class="player" aria-label="Music player" bind:clientHeight={height} {@attach links}>
    {#if open}
      <div class="sheet">
        <div class="row spread"><h2>{open === 'lyrics' ? 'Lyrics' : 'Up next'}</h2><button class="quiet" onclick={() => (open = '')}>Close</button></div>
        {#if open === 'lyrics'}
          {#if problem}<p class="error">{problem}</p>
          {:else if !lyrics}<p class="muted">Loading…</p>
          {:else if !lyrics.lines.length}<p class="muted">There are no lyrics for this song.</p>
          {:else}
            <ul class="lyrics" {@attach follow}>
              {#each lyrics.lines as l, i (i)}
                <li class={{ now: i === line, timed: lyrics.timed }}>
                  {#if lyrics.timed && l.text}<button class="quiet" aria-current={i === line} onclick={() => player.seek(l.at / 1000)}>{l.text}</button>{:else}{l.text || '\u00a0'}{/if}
                </li>
              {/each}
            </ul>
          {/if}
        {:else}
          <ul class="list queue">
            {#each next as e (e)}
              <li>
                <button class="quiet jump" onclick={() => player.jump(e)}><strong>{e.song.title}</strong><span class="muted">{e.song.artist}</span></button>
                <button class="quiet" onclick={() => player.remove(e)} aria-label="Remove {e.song.title} from the queue">✕</button>
              </li>
            {:else}<li class="muted">Nothing. Add songs with the + next to them.</li>{/each}
          </ul>
        {/if}
      </div>
    {/if}
    {#if player.error}<p class="error problem" role="alert">{player.error}</p>{/if}
    <div class="bar">
      <a class="now" href="/music/album/{song.albumId}">
        <div class="cover"><Cover id={song.albumId} title={song.album} has={song.image} /></div>
        <span><strong>{song.title}</strong><span class="muted">{song.artist}</span></span>
      </a>
      <div class="middle">
        <div class="buttons">
          <button class={['quiet', 'extra', { on: player.shuffled }]} aria-pressed={player.shuffled} aria-label="Shuffle" title="Shuffle" onclick={() => player.shuffle()}>{@render icon('M16 3h5v5h-2V6.4l-4.3 4.3-1.4-1.4L17.6 5H16V3ZM3 5h3.4l12 12H19v-1.6h2V21h-5v-2h1.6L5.6 7H3V5Zm0 12h2.6l3.7-3.7 1.4 1.4L6.4 19H3v-2Z')}</button>
          <button class="quiet" aria-label="Previous" title="Previous" onclick={() => player.previous()}>{@render icon('M6 5h2v14H6V5Zm13 0v14L9 12l10-7Z')}</button>
          <button class="primary go" aria-label={player.playing ? 'Pause' : 'Play'} onclick={() => player.toggle()}>{@render icon(player.playing ? 'M7 5h4v14H7V5Zm6 0h4v14h-4V5Z' : 'M8 5v14l11-7L8 5Z')}</button>
          <button class="quiet" aria-label="Next" title="Next" onclick={() => player.next()}>{@render icon('M16 5h2v14h-2V5ZM5 5l10 7L5 19V5Z')}</button>
          <button class={['quiet', 'extra', { on: player.repeat !== 'off' }]} aria-label={repeats[player.repeat]} title={repeats[player.repeat]} onclick={() => player.cycle()}>{@render icon('M17 2l4 4-4 4V7H7v4H5V5h12V2ZM7 22l-4-4 4-4v3h10v-4h2v6H7v3Z')}{#if player.repeat === 'one'}<small>1</small>{/if}</button>
        </div>
        <div class="seek">
          <span class="muted">{player.waiting ? '…' : clock(dragging ?? player.position)}</span>
          <input type="range" aria-label="Position" aria-valuetext={clock(dragging ?? player.position)} min="0" max={player.duration || 1} step="any" value={dragging ?? player.position}
            oninput={(e) => (dragging = e.currentTarget.valueAsNumber)} onchange={(e) => { player.seek(e.currentTarget.valueAsNumber); dragging = null }} />
          <span class="muted">{clock(player.duration)}</span>
        </div>
      </div>
      <div class="side">
        <button class={['quiet', { on: open === 'lyrics' }]} aria-expanded={open === 'lyrics'} onclick={() => toggle('lyrics')}>Lyrics</button>
        <button class={['quiet', { on: open === 'queue' }]} aria-expanded={open === 'queue'} onclick={() => toggle('queue')}>Queue</button>
        <input class="volume" type="range" aria-label="Volume" min="0" max="1" step="0.01" value={player.volume} oninput={(e) => player.setVolume(e.currentTarget.valueAsNumber)} />
        <button class="quiet" aria-label="Close the player" title="Close" onclick={() => player.stop()}>✕</button>
      </div>
    </div>
  </section>
{/if}

<style>
  .player { position: fixed; inset: auto 0 0; z-index: 20; background: var(--panel); border-top: 1px solid var(--line); padding-bottom: env(safe-area-inset-bottom); }
  .bar { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1.4fr) minmax(0, 1fr); align-items: center; gap: 16px; padding: 8px clamp(12px, 3vw, 32px); }
  .now { display: flex; align-items: center; gap: 12px; min-width: 0; }
  .now > span { display: grid; min-width: 0; }
  .now > span > * { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .now span span { font-size: 0.875rem; }
  .cover { width: 52px; flex: none; }
  .middle { display: grid; min-width: 0; }
  .buttons { display: flex; align-items: center; justify-content: center; gap: 4px; }
  .buttons button { width: 44px; padding: 0; position: relative; }
  .go { border-radius: 50%; }
  small { position: absolute; right: 7px; bottom: 5px; font-size: 0.65rem; font-weight: 700; }
  .on { color: var(--accent); }
  .seek { display: flex; align-items: center; gap: 10px; font-size: 0.8rem; font-variant-numeric: tabular-nums; }
  .seek span { min-width: 4.5ch; text-align: center; }
  input[type='range'] { flex: 1; min-width: 0; min-height: 24px; padding: 0; border: 0; background: none; accent-color: var(--accent); }
  .side { display: flex; align-items: center; justify-content: flex-end; min-width: 0; }
  .side button { padding: 0 10px; }
  input.volume { flex: 0 1 100px; }
  .problem { padding: 8px 16px 0; text-align: center; }
  .sheet { padding: 12px clamp(12px, 3vw, 32px) 0; border-bottom: 1px solid var(--line); }
  .sheet > :global(ul) { max-height: min(50vh, 460px); overflow-y: auto; position: relative; }
  .sheet > p { padding: 16px 0 24px; }
  .lyrics { list-style: none; margin: 0; padding: 0 0 24px; font-size: 1.15rem; }
  .lyrics li { color: var(--text); padding: 2px 0; }
  .lyrics li.timed { color: var(--muted); }
  .lyrics li.now { color: var(--text); font-weight: 600; }
  .lyrics button { padding: 0; min-height: 36px; white-space: normal; text-align: left; justify-content: flex-start; font-weight: inherit; }
  .queue li { padding: 0; }
  .jump { flex: 1; min-width: 0; display: grid; justify-content: start; text-align: left; gap: 0; padding: 6px 0; }
  .jump * { overflow: hidden; text-overflow: ellipsis; }
  @media (max-width: 860px) {
    .bar { grid-template-columns: minmax(0, 1fr) auto; gap: 4px 8px; }
    .middle { display: contents; }
    .seek { grid-column: 1 / -1; order: 3; }
    .side { grid-column: 1 / -1; order: 4; justify-content: space-between; }
    .extra, input.volume { display: none; }
  }
</style>
