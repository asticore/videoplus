<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import { canRecord, countryName, day, episode, time, type Recording, type Recordings, type Rule } from './api'
  import Nav from './Nav.svelte'
  import RuleForm from './RuleForm.svelte'

  let data = $state<Recordings | null>(null)
  let error = $state('')
  let adding = $state(false)

  async function load() {
    try { data = await get<Recordings>('/api/livetv/recordings') } catch (e) { error = message(e) }
  }
  void load()
  $effect(() => onUpdate((u) => { if (u.type === 'livetv.recordings' || u.type.startsWith('library.')) void load() }))
  async function run(method: 'POST' | 'DELETE', path: string) {
    error = ''
    try { await api(method, path) } catch (e) { error = message(e) }
    await load()
  }
  const of = (...status: Recording['status'][]) => (data?.recordings ?? []).filter((r) => status.includes(r.status))
  const sections = $derived([
    { title: 'Recording now', list: of('recording', 'saving') },
    { title: 'Planned', list: of('scheduled').sort((a, b) => a.start - b.start) },
    { title: 'Recorded', list: of('done').sort((a, b) => b.start - a.start) },
    { title: 'Did not work', list: of('failed').sort((a, b) => b.start - a.start) },
    { title: 'Removed', list: of('trashed', 'cancelled').sort((a, b) => b.start - a.start), note: 'Removed recordings are kept until you delete them.' },
  ].filter((s) => s.list.length))
  const remove: Partial<Record<Recording['status'], string>> = { scheduled: 'Cancel', recording: 'Stop', done: 'Remove', failed: 'Clear', cancelled: 'Forget', trashed: 'Delete now' }

  const clock = (m: number) => new Date(2000, 0, 1, 0, m).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  const name = (r: Rule) => r.title || r.words || r.category
  const about = (r: Rule) => [
    r.title && r.match === 'contains' ? 'Title contains this' : '',
    r.title && r.words ? `Words: ${r.words}` : '',
    r.category && name(r) !== r.category ? r.category : '',
    r.channel || (r.country ? countryName(r.country) : 'Any channel'),
    r.days ? ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'].filter((_, i) => r.days & (1 << i)).join(', ') : '',
    r.from !== r.to ? `${clock(r.from)} to ${clock(r.to)}` : '',
    r.newOnly ? 'New ones only' : '',
  ].filter(Boolean).join(' · ')

  function drop(r: Recording) {
    if (r.status === 'trashed' && !confirm(`Delete ${r.title} for good?`)) return
    if (r.status === 'done' && !confirm(`Remove ${r.title}? You can restore it.`)) return
    void run('DELETE', `/api/livetv/recordings/${r.id}`)
  }
</script>

<div class="stack">
  <Nav />
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if data}
    {#if data.ready && canRecord()}
      {#if adding}<RuleForm close={() => { adding = false; void load() }} />{:else}<div><button onclick={() => (adding = true)}>New recording rule</button></div>{/if}
    {/if}
    {#if !data.ready}
      <section class="panel stack">
        <h2>Choose where recordings go</h2>
        {#if app.user?.role === 'admin'}<p class="muted">Recording starts working once there is a folder for it.</p><div><a class="button primary" href="/settings/livetv-2">Choose a folder</a></div>
        {:else}<p class="muted">Ask an admin to choose a folder for recordings.</p>{/if}
      </section>
    {:else if !sections.length && !data.rules.length}
      <section class="panel stack"><h2>Nothing recorded yet</h2><p class="muted">Choose a programme in the guide and press Record.</p><div><a class="button primary" href="/livetv/guide">Open the guide</a></div></section>
    {/if}
    {#each sections as s (s.title)}
      <section class="panel">
        <h2>{s.title}</h2>
        {#if s.note}<p class="muted">{s.note}</p>{/if}
        <ul class="list">
          {#each s.list as r (r.id)}
            <li>
              <span class="break">
                <strong>{r.title}</strong>{#if episode(r)}<span class="muted episode">{episode(r)}</span>{/if}<br />
                <span class="muted">{r.channel} · {day(r.start)} {time(r.start)} to {time(r.stop)}{r.status === 'saving' ? ' · Saving' : ''}</span>
                {#if r.conflict}<br /><span class="error">Your provider does not allow this many channels at the same time, so this may fail.</span>{/if}
                {#if r.error}<br /><span class="error">{r.error}</span>{/if}
              </span>
              <span class="row actions">
                {#if r.itemId && r.status === 'done'}<a class="button primary" href="/watch/{r.itemId}">Play</a>{/if}
                {#if r.status === 'trashed' || r.status === 'cancelled'}<button onclick={() => run('POST', `/api/livetv/recordings/${r.id}/restore`)}>{r.status === 'trashed' ? 'Restore' : 'Record after all'}</button>{/if}
                {#if remove[r.status]}<button class={['quiet', { danger: r.status === 'trashed' }]} onclick={() => drop(r)}>{remove[r.status]}</button>{/if}
              </span>
            </li>
          {/each}
        </ul>
      </section>
    {/each}
    {#if data.rules.length}
      <section class="panel">
        <h2>Recording rules</h2>
        <ul class="list">
          {#each data.rules as r (r.id)}
            <li><span class="break"><strong>{name(r)}</strong><br /><span class="muted">{about(r)}</span></span>
              <button class="quiet" onclick={() => { if (confirm(`Stop recording ${name(r)}? Its planned recordings are cancelled. What was recorded stays.`)) void run('DELETE', `/api/livetv/rules/${r.id}`) }}>Stop recording</button></li>
          {/each}
        </ul>
      </section>
    {/if}
  {/if}
</div>

<style>
  .episode { margin-left: 8px; }
  .actions { flex: none; justify-content: flex-end; }
  @media (max-width: 640px) { .list > li { flex-direction: column; align-items: flex-start; } }
</style>
