<script lang="ts">
  import { untrack } from 'svelte'
  import { api, get, message } from '../../lib/api'
  import { when } from '../../lib/format'
  import { query, type ChannelDetail, type Group } from './api'

  type GuideChannel = { id: number; name: string; extId: string; source: string }
  let { channel: given, groups, close }: { channel: ChannelDetail; groups: Group[]; close: () => void } = $props()
  let c = $state(untrack(() => given))
  let form = $state(untrack(() => ({ name: given.name, number: given.number, groupId: given.groupId, hidden: given.hidden })))
  let logo = $state<string | null>(null) // null keeps the current one
  let dialog = $state<HTMLDialogElement>()
  let q = $state('')
  let guides = $state<GuideChannel[]>([])
  let error = $state('')
  $effect(() => dialog?.showModal())
  $effect(() => {
    const text = q.trim()
    if (!text) { guides = []; return }
    const wait = setTimeout(() => { void get<GuideChannel[]>(`/api/livetv/guide/channels?${query({ q: text })}`).then((g) => (guides = g), (e) => (error = message(e))) }, 250)
    return () => clearTimeout(wait)
  })

  async function put(body: object) {
    error = ''
    try { c = await api<ChannelDetail>('PUT', `/api/livetv/channels/${c.id}`, body); return true } catch (e) { error = message(e); return false }
  }
  async function save(e: SubmitEvent) {
    e.preventDefault()
    if (await put({ ...form, ...(logo === null ? {} : { logo }) })) dialog?.close()
  }
  async function guide(id: number) { if (await put({ guideId: id })) { q = ''; guides = [] } }
  function up(i: number) {
    const ids = c.addresses.map((a) => a.id)
    ;[ids[i - 1], ids[i]] = [ids[i], ids[i - 1]]
    void put({ streams: ids })
  }
  async function split(streamId: number) {
    error = ''
    try { await api('POST', `/api/livetv/channels/${c.id}/split`, { streamId }); c = await get(`/api/livetv/channels/${c.id}`) } catch (e) { error = message(e) }
  }
</script>

<dialog bind:this={dialog} onclose={close} aria-labelledby="edit-channel">
  <form class="stack" onsubmit={save}>
    <h2 id="edit-channel">{c.name}</h2>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="two"><label>Name<input bind:value={form.name} required /></label><label>Number<input bind:value={form.number} inputmode="decimal" /></label></div>
    <label>Group<select bind:value={form.groupId}>{#each groups as g (g.id)}<option value={g.id}>{g.name}</option>{/each}</select></label>
    <label>Logo address<input value={logo ?? ''} oninput={(e) => (logo = e.currentTarget.value.trim())} placeholder={c.logo && logo === null ? 'Leave empty to keep the current logo' : 'https://'} autocapitalize="off" /></label>
    {#if c.logo && logo === null}<div><button type="button" class="quiet" onclick={() => (logo = '')}>Remove the logo</button></div>{/if}
    <label class="check"><input type="checkbox" bind:checked={form.hidden} /> Hide this channel</label>

    <h2>TV guide</h2>
    <p>{c.guide || 'No guide'}{c.guide ? (c.guideManual ? ', chosen by you' : ', matched automatically') : ''}</p>
    <label>Choose another<input type="search" bind:value={q} placeholder="Search guide channels" /></label>
    {#if guides.length}<div class="found">{#each guides as g (g.id)}<button type="button" class="quiet" onclick={() => guide(g.id)}><span>{g.name}<br /><span class="muted">{g.extId} · {g.source}</span></span></button>{/each}</div>{/if}
    <div class="row">{#if c.guideManual}<button type="button" onclick={() => guide(-1)}>Match automatically</button>{/if}{#if c.guide}<button type="button" onclick={() => guide(0)}>Use no guide</button>{/if}</div>

    <h2>Addresses</h2>
    <p class="muted">They are tried from top to bottom.</p>
    <ul class="list">
      {#each c.addresses as a, i (a.id)}
        <li>
          <span class="break"><strong>{a.name}</strong><br /><span class="muted">{a.source}{a.missing ? ' · No longer in the list' : ''}{a.triedAt ? ` · Tried ${when(a.triedAt)}` : ''}</span>{#if a.error}<br /><span class="error">{a.error}</span>{/if}</span>
          {#if c.addresses.length > 1}<span class="row keep"><button type="button" disabled={!i} onclick={() => up(i)} aria-label="Try {a.name} earlier">↑</button><button type="button" onclick={() => split(a.id)}>Split off</button></span>{/if}
        </li>
      {/each}
    </ul>
    <div class="row"><button class="primary">Save</button><button type="button" class="quiet" onclick={() => dialog?.close()}>Close</button></div>
  </form>
</dialog>

<style>
  dialog { width: min(620px, calc(100% - 24px)); max-height: calc(100dvh - 32px); border: 1px solid var(--line); border-radius: 14px; padding: 24px; background: var(--panel); color: var(--text); }
  dialog::backdrop { background: rgb(0 0 0 / 0.6); }
  .two { display: grid; grid-template-columns: minmax(0, 1fr) 110px; gap: 12px; }
  .found { max-height: 220px; overflow-y: auto; border: 1px solid var(--line); border-radius: var(--radius); }
  .found button { width: 100%; justify-content: flex-start; text-align: left; white-space: normal; padding: 8px 12px; }
  .keep { flex: none; }
</style>
