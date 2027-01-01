<script lang="ts">
  import { clock } from '../../lib/format'
  import Pick from '../../components/Pick.svelte'
  import type { Chosen } from '../../lib/chosen.svelte'
  import type { Song } from './api'
  import { addLast, addNext, play } from './play'

  /** album leaves out what an album's own page already shows. */
  let { songs, album = false, chosen }: { songs: Song[]; album?: boolean; chosen?: Chosen } = $props()
  const discs = $derived(album && songs.some((s) => s.disc > 1))
</script>

<ol class="list">
  {#each songs as s, i (s.id)}
    {#if discs && s.disc !== songs[i - 1]?.disc}<li class="disc"><h2>Disc {s.disc}</h2></li>{/if}
    <li class={{ choosing: chosen?.on }}><Pick chosen={chosen?.on ? chosen : undefined} id={s.id} name={s.title}>
      <button class="quiet song" onclick={() => play(songs, i)} aria-label="Play {s.title} by {s.artist}">
        {#if album}<span class="number muted">{s.number || ''}</span>{/if}
        <span class="names">
          <strong>{s.title}</strong>
          <span class="muted">{album ? (songs.some((x) => x.artist !== s.artist) ? s.artist : '') : `${s.artist} · ${s.album}`}</span>
        </span>
      </button>
      <span class="muted time">{clock(s.durationMs / 1000)}</span>
      <button class="quiet more" onclick={() => addNext([s])} aria-label="Play {s.title} next" title="Play next">↳</button>
      <button class="quiet more" onclick={() => addLast([s])} aria-label="Add {s.title} to the queue" title="Add to queue">+</button>
    </Pick></li>
  {/each}
</ol>

<style>
  .choosing > :global(.pick) { display: flex; align-items: center; flex: 1; padding-left: 40px; }
  li { padding: 0 !important; gap: 4px !important; }
  li.disc { padding: 20px 0 8px !important; }
  .song { flex: 1; min-width: 0; min-height: 56px; justify-content: flex-start; text-align: left; padding: 6px 8px; gap: 12px; }
  .song:hover { background: var(--raised); }
  .number { width: 2ch; text-align: right; font-variant-numeric: tabular-nums; flex: none; }
  .names { display: grid; min-width: 0; }
  .names > * { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .names strong { font-weight: 600; }
  .names span { font-size: 0.875rem; }
  .names span:empty { display: none; }
  .time { font-variant-numeric: tabular-nums; }
  .more { padding: 0; width: 44px; font-size: 1.2rem; color: var(--muted); }
</style>
