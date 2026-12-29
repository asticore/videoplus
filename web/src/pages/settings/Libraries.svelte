<script lang="ts">
  import LibraryForm from '../../components/LibraryForm.svelte'
  import { api, get, message, type Library } from '../../lib/api'
  import { app, loadLibraries } from '../../lib/app.svelte'
  import { when } from '../../lib/format'

  let editing = $state<number | 'new' | null>(null)
  let removing = $state<number | null>(null)
  let error = $state('')
  let note = $state('')
  let kinds = $state<{ id: string; name: string }[]>([])
  let adding = $state('')
  get<{ id: string; name: string }[]>('/api/kinds').then((k) => (kinds = k), (e) => (error = message(e)))
  // Refused while movie and show details are switched off, which needs no notice.
  let noKey = $state(false)
  get<{ tmdb: boolean; tvdb: boolean }>('/api/metadata/settings').then((s) => (noKey = !s.tmdb && !s.tvdb), () => {})
  const missing = $derived(kinds.filter((k) => !app.libraries.some((l) => l.kind === k.id)))
  function add(kind: string) { adding = kind; editing = 'new' }

  async function scan(l: Library, full = false) {
    error = ''
    try { await api('POST', `/api/libraries/${l.id}/scan${full ? '?full=1' : ''}`); note = `Scanning ${l.name}.` } catch (e) { error = message(e) }
  }
  async function remove(l: Library) {
    error = ''
    try { await api('DELETE', `/api/libraries/${l.id}`); removing = null; await loadLibraries() } catch (e) { error = message(e) }
  }
  const close = () => (editing = null)
  // An adult library is saved, but stays out of this list until the private area
  // is unlocked. Without a word here it looks as if nothing happened.
  let hidden = $state(false)
  function added(kind: string) {
    close()
    hidden = kind === 'adult' && !app.libraries.some((l) => l.kind === 'adult')
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if hidden}
  <p class="panel" role="status">The adult library was added. It is private, so it stays hidden until you <a href="/settings/adult"><u>set a PIN for your account</u></a> and unlock it under Private.</p>
{/if}
{#if note}<p role="status" class="muted">{note}</p>{/if}
{#if noKey && app.libraries.some((l) => l.kind === 'movies' || l.kind === 'tv')}
  <p class="panel">Titles have no pictures or descriptions yet, because there is no TheTVDB or TMDB key. <a href="/settings/metadata" style="text-decoration: underline">Add one</a>.</p>
{/if}
{#each app.libraries as l (l.id)}
  <section class="panel stack">
    {#if editing === l.id}
      <LibraryForm library={l} saved={close} cancel={close} />
    {:else}
      <div>
        <h2>{l.name}</h2>
        <p class="muted">{l.items} {l.items === 1 ? 'title' : 'titles'} · {l.lastScannedAt ? `scanned ${when(l.lastScannedAt)}` : 'not scanned yet'}</p>
        {#each l.folders as f (f.nodeId + f.path)}<p class="muted break">{f.path}</p>{/each}
      </div>
      {#if l.lastError}<p class="error break problem">{l.lastError}</p>{/if}
      {#if removing === l.id}
        <p>Remove {l.name}? Watch history for it is lost. Your files are not touched.</p>
        <div class="row"><button class="danger" onclick={() => remove(l)}>Remove library</button><button class="quiet" onclick={() => (removing = null)}>Keep it</button></div>
      {:else}
        <div class="row">
          <button onclick={() => scan(l)}>Scan now</button>
          <button onclick={() => scan(l, true)}>Read all details again</button>
          <button onclick={() => (editing = l.id)}>Edit</button>
          <button class="quiet danger" onclick={() => (removing = l.id)}>Remove</button>
        </div>
      {/if}
    {/if}
  </section>
{/each}
{#if editing === 'new'}
  <section class="panel">{#key adding}<LibraryForm type={adding} saved={added} cancel={close} />{/key}</section>
{:else}
  <div><button class="primary" onclick={() => add('')}>Add a library</button></div>
  {#if missing.length}
    <section class="panel stack">
      <h2>Types with no folder yet</h2>
      <ul class="list">
        {#each missing as k (k.id)}<li><span>{k.name}</span><button onclick={() => add(k.id)}>Choose folder</button></li>{/each}
      </ul>
    </section>
  {/if}
{/if}

<style>.problem { white-space: pre-line; }</style>
