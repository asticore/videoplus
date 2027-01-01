<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { places, type Overview, type Target } from './types'

  let { done }: { done: () => void } = $props()
  let targets = $state<Target[]>([])
  let links = $state('')
  let files = $state<FileList>()
  let to = $state('')
  let paused = $state(false)
  let busy = $state(false)
  let said = $state('')
  let errors = $state<string[]>([])

  const all = $derived(places(targets))
  get<Overview>('/api/arr/overview').then((o) => { targets = o.targets; to = places(o.targets)[0].id }, (e) => (errors = [message(e)]))

  async function encode(f: File): Promise<string> {
    if (f.size > 10_000_000) throw new Error('A file can be up to 10 MB.')
    return btoa(Array.from(new Uint8Array(await f.arrayBuffer()), (b) => String.fromCharCode(b)).join(''))
  }
  async function add(e: SubmitEvent) {
    e.preventDefault()
    const form = e.target as HTMLFormElement
    const place = all.find((p) => p.id === to)!
    const where = { category: place.kind, library: place.library, root: place.root, paused }
    const urls = links.split(/\s+/).filter(Boolean)
    const failed: string[] = []
    busy = true
    errors = []
    said = ''
    let n = 0
    const send = async (name: string, body: () => Promise<object>) => {
      try { await api('POST', '/api/arr/queue/paste', { ...where, ...(await body()) }); n++ } catch (e) { errors.push(`${name.slice(0, 80)}: ${message(e)}`); return false }
      return true
    }
    for (const link of urls) if (!(await send(link, async () => ({ link })))) failed.push(link)
    for (const f of files ?? []) await send(f.name, async () => ({ name: f.name, file: await encode(f) }))
    links = failed.join('\n')
    files = undefined
    form.reset()
    said = n ? `${n === 1 ? 'One download' : `${n} downloads`} added.` : ''
    busy = false
    done()
  }
</script>

<form class="panel stack" onsubmit={add}>
  <h2>Add downloads</h2>
  <label>Magnet links, or web addresses of .torrent or .nzb files, one on each line<textarea rows="3" bind:value={links} autocapitalize="off" spellcheck="false"></textarea></label>
  <label>Or choose .torrent or .nzb files<input type="file" accept=".torrent,.nzb" multiple bind:files /></label>
  <label>Where should it go?<select bind:value={to}>{#each all as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
  <label class="check"><input type="checkbox" bind:checked={paused} />Add it paused, so that I can choose files first</label>
  <div><button class="primary" disabled={busy || !to || (!links.trim() && !files?.length)}>{busy ? 'Adding…' : 'Download'}</button></div>
  {#if said}<p role="status">{said}</p>{/if}
  {#each errors as e, i (i)}<p class="error break" role="alert">{e}</p>{/each}
</form>

<style>
  textarea { width: 100%; padding: 10px 12px; border: 1px solid var(--line); border-radius: var(--radius); background: var(--bg); font: inherit; color: inherit; resize: vertical; }
</style>
