<script lang="ts">
  // What the watching module adds on top of the video player.
  import { api, get, message } from '../../lib/api'
  import { go } from '../../lib/router.svelte'
  import type { ListDetail, Marker, Room } from './api'

  let { video, itemId, fileId, at, paused, menu, seek, next }: {
    video: HTMLVideoElement; itemId: number; fileId: number; at: number; paused: boolean; menu: boolean
    seek: (seconds: number) => void; next: (() => void) | null
  } = $props()

  const query = new URLSearchParams(window.location.search)
  let code = $state(query.get('together') ?? '')
  const list = query.get('list')
  let room = $state<Room | null>(null)
  let markers = $state<Marker[]>([])
  let error = $state('')

  $effect(() => { get<Marker[]>(`/api/watching/files/${fileId}/markers`).then((m) => (markers = m), () => {}) })
  const skip = $derived(markers.find((m) => at * 1000 >= m.startMs - 1000 && at * 1000 < m.endMs - 1000))
  const labels = { intro: 'Skip intro', credits: 'Skip credits' }
  function jump(m: Marker) {
    // Credits that run to the end lead straight to the next episode.
    if (m.kind === 'credits' && next && video.duration - (m.endMs / 1000 - at) - video.currentTime < 20) next()
    else seek(m.endMs / 1000)
  }

  /** In a playlist or collection, the next title follows this one. */
  export async function following(): Promise<string> {
    if (!list) return ''
    const d = await get<ListDetail>(`/api/watching/lists/${list}`)
    const after = d.items[d.items.findIndex((i) => i.id === itemId) + 1]
    return after?.playable ? `/watch/${after.id}?list=${list}` : ''
  }

  // Watching together. What this player does is sent to the room, and what the
  // room says is applied here. quiet stops the second from echoing as the first.
  let quiet = Date.now() + 3000
  function apply(r: Room) {
    room = r
    if (r.itemId !== itemId) { go(`/watch/${r.itemId}?together=${r.code}`, true); return }
    quiet = Date.now() + 2000
    if (Math.abs(r.position / 1000 - at) > 2.5) seek(r.position / 1000)
    if (r.playing && video.paused) void video.play().catch(() => {})
    else if (!r.playing && !video.paused) video.pause()
  }
  async function tell() {
    if (!code || Date.now() < quiet) return
    try {
      room = await api<Room>('PUT', `/api/watching/together/${code}`, { itemId, playing: !video.paused, position: Math.round(at * 1000) })
    } catch (e) { error = message(e) }
  }
  $effect(() => {
    if (!code) return
    let live = true
    ;(async () => {
      let revision = 0
      while (live) {
        try {
          const r = await get<Room>(`/api/watching/together/${code}?revision=${revision}`)
          if (!live) return
          // Someone who has just moved to the next episode takes the room along.
          if (revision === 0 && query.get('lead') && r.itemId !== itemId) {
            revision = r.revision
            quiet = 0
            await tell()
            continue
          }
          if (r.revision !== revision) { revision = r.revision; apply(r) } else room = r
        } catch (e) {
          error = message(e)
          await new Promise((done) => setTimeout(done, 5000))
        }
      }
    })()
    return () => { live = false }
  })
  $effect(() => {
    const events = ['play', 'pause', 'seeked']
    for (const e of events) video.addEventListener(e, tell)
    return () => events.forEach((e) => video.removeEventListener(e, tell))
  })
  async function together() {
    try {
      const r = await api<Room>('POST', '/api/watching/together', { itemId, playing: !paused, position: Math.round(at * 1000) })
      history.replaceState(null, '', `/watch/${itemId}?together=${r.code}`)
      code = r.code
    } catch (e) { error = message(e) }
  }
  // Who else may watch this, and asking them to.
  type Person = { id: number; name: string; online: boolean }
  let people = $state<Person[]>([])
  let asked = $state<number[]>([])
  $effect(() => { if (menu) get<Person[]>(`/api/watching/people/${itemId}`).then((p) => (people = p), () => {}) })
  async function ask(p: Person) {
    try {
      if (!code) await together()
      await api('POST', `/api/watching/together/${code}/invite`, { userId: p.id })
      asked = [...asked, p.id]
    } catch (e) { error = message(e) }
  }
  const invite = $derived(`${window.location.origin}/watching/together/${code}`)

  // Casting. AirPlay comes with Safari. Chromecast needs Google's script, which
  // is only fetched when someone asks to cast, and only works over https.
  const airplay = 'WebKitPlaybackTargetAvailabilityEvent' in window
  const chrome = 'chrome' in window && window.isSecureContext
  async function cast() {
    error = ''
    try {
      const c = await api<{ path: string; type: string }>('POST', '/api/watching/cast', { fileId })
      const url = window.location.origin + c.path
      if (airplay) {
        video.pause()
        video.src = url
        video.currentTime = at
        ;(video as any).webkitShowPlaybackTargetPicker()
        await video.play().catch(() => {})
        return
      }
      const w = window as any
      if (!w.cast) {
        await new Promise<void>((done, fail) => {
          w.__onGCastApiAvailable = (ok: boolean) => (ok ? done() : fail(new Error('Casting is not available in this browser.')))
          const script = document.createElement('script')
          script.src = 'https://www.gstatic.com/cv/js/sender/v1/cast_sender.js?loadCastFramework=1'
          script.onerror = () => fail(new Error('Could not load Google’s casting script.'))
          document.head.append(script)
        })
        w.cast.framework.CastContext.getInstance().setOptions({ receiverApplicationId: w.chrome.cast.media.DEFAULT_MEDIA_RECEIVER_APP_ID })
      }
      const context = w.cast.framework.CastContext.getInstance()
      await context.requestSession()
      const request = new w.chrome.cast.media.LoadRequest(new w.chrome.cast.media.MediaInfo(url, c.type))
      request.currentTime = at
      await context.getCurrentSession().loadMedia(request)
      video.pause()
    } catch (e) { if (e !== 'cancel') error = e instanceof Error ? e.message : 'Casting did not start. The television may not play this kind of file.' }
  }
</script>

{#if skip}<button class="skip primary" onclick={() => jump(skip)}>{labels[skip.kind]}</button>{/if}
{#if menu}
  <div class="extra">
    {#if airplay || chrome}<button onclick={cast}>Cast to a television</button>{/if}
    {#if !code}<button onclick={together}>Watch together</button>{/if}
    {#if people.length}
      <details>
        <summary>People with access</summary>
        {#each people as p (p.id)}
          <div><span>{p.name}{p.online ? ' (online)' : ''}</span><button onclick={() => ask(p)} disabled={asked.includes(p.id)}>{asked.includes(p.id) ? 'Asked' : 'Ask to watch'}</button></div>
        {/each}
      </details>
    {/if}
  </div>
{/if}
{#if code}
  <p class="group">Watching together: {room?.people.join(', ')}<br /><span>Invite with {invite}</span></p>
{/if}
{#if error}<p class="group fail" role="alert">{error}</p>{/if}

<style>
  details { padding: 8px 12px; border-radius: 10px; background: rgb(20 18 21 / 0.9); max-height: 60vh; overflow-y: auto; }
  details div { display: flex; gap: 12px; align-items: center; justify-content: space-between; margin-top: 8px; }
  .skip { position: absolute; right: clamp(12px, 3vw, 32px); bottom: 130px; z-index: 1; }
  .extra { align-items: flex-start; flex-wrap: wrap; justify-content: flex-end; position: absolute; right: clamp(12px, 3vw, 32px); top: 16px; display: flex; gap: 8px; z-index: 2; }
  .group { position: absolute; left: clamp(12px, 3vw, 32px); top: 84px; max-width: min(90%, 420px); padding: 8px 12px; border-radius: 10px; background: rgb(20 18 21 / 0.85); font-size: 0.875rem; overflow-wrap: anywhere; user-select: text; }
  .group span { color: #b8b0b6; }
  .fail { top: auto; bottom: 190px; color: #ff8b8b; }
</style>
