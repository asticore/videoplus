<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { comeBack } from '../../lib/restart'

  type Page = {
    version: string; supported: boolean; hasToken: boolean; prereleases: boolean
    checked: boolean; checkError: string; latest: string; notes: string; available: boolean
    installing: boolean; step: string; failure: string; problem: string
    canRollBack: boolean; rollBackTo: string; losesData: boolean
    auto: boolean; hour: number; timeZone: string; checkedAt: number; result: string
  }
  let page = $state<Page | null>(null)
  let token = $state('')
  let busy = $state('')
  let error = $state('')
  let ask = $state('') // "install" or "rollback", waiting for a yes
  let gone = false // the page was left

  async function run(doing: string, fn: () => Promise<unknown>) {
    error = ''
    busy = doing
    try { await fn() } catch (e) { error = message(e) }
    busy = ''
  }
  const check = () => run('Looking for a newer version…', async () => { page = await api<Page>('POST', '/api/updates/check') })

  /** Waits while the server downloads and backs up, and then while it starts again. */
  async function follow() {
    while (page?.installing && !gone) {
      busy = `${page.step}…`
      await new Promise((r) => setTimeout(r, 1000))
      const now = await get<Page>('/api/updates').catch(() => null)
      if (!now || (!now.installing && !now.failure)) break // it is starting again
      page = now
    }
    if (gone || page?.failure) return
    busy = 'Video Plus starts again…'
    await comeBack()
  }
  const install = () => { ask = ''; void run('Starting…', async () => { page = await api<Page>('POST', '/api/updates/install'); await follow() }) }
  const rollBack = () => { ask = ''; void run('Going back. Video Plus starts again…', async () => { await api('POST', '/api/updates/rollback'); await comeBack() }) }

  const save = (change: { token?: string; prereleases?: boolean; auto?: boolean; hour?: number }) => run('Saving…', async () => {
    page = await api<Page>('PUT', '/api/updates/settings', change)
    token = ''
  })
  const saveToken = (e: Event) => { e.preventDefault(); if (token.trim()) void save({ token }) }

  $effect(() => {
    gone = false
    void run('', async () => {
      page = await get<Page>('/api/updates')
      if (page.installing) await follow()
      else if (page.supported) await check()
    })
    return () => { gone = true }
  })
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if busy}<p role="status">{busy}</p>{/if}
{#if page}
  {#if page.problem}<p class="error" role="alert">{page.problem}</p>{/if}
  <section class="panel stack">
    <p>This is version {page.version}.</p>
    {#if !page.supported}
      <p class="muted">This is a development build, which does not update itself.</p>
    {:else}
      {#if page.failure}<p class="error" role="alert">The update did not happen. {page.failure}</p>{/if}
      {#if page.checkError}<p class="error" role="alert">{page.checkError}</p>
      {:else if page.available}
        <h2>Version {page.latest} is ready</h2>
        {#if page.notes}<pre class="notes">{page.notes}</pre>{/if}
      {:else if page.checked && page.latest && page.latest !== page.version}<p class="muted">The newest release is {page.latest}, which cannot be installed from here.</p>
      {:else if page.checked}<p class="muted">There is no newer version.</p>{/if}
      {#if ask === 'install'}
        <p>Video Plus backs up your data, installs version {page.latest} and starts again. Anything playing stops.</p>
        <div class="row"><button class="primary" disabled={!!busy} onclick={install}>Update now</button><button class="quiet" onclick={() => (ask = '')}>Cancel</button></div>
      {:else}
        <div class="row">
          {#if page.available}<button class="primary" disabled={!!busy} onclick={() => (ask = 'install')}>Update…</button>{/if}
          <button disabled={!!busy} onclick={check}>Check again</button>
        </div>
      {/if}
    {/if}
  </section>

  {#if page.canRollBack}
    <section class="panel stack">
      <h2>Go back to {page.rollBackTo ? `version ${page.rollBackTo}` : 'the installed version'}</h2>
      <p class="muted">{page.losesData ? 'This also restores the backup made before the update. Watch history, settings and everything else changed since then is lost.' : 'Your data stays as it is.'}</p>
      {#if ask === 'rollback'}<div class="row"><button class="danger" disabled={!!busy} onclick={rollBack}>Go back</button><button class="quiet" onclick={() => (ask = '')}>Cancel</button></div>
      {:else}<div><button disabled={!!busy} onclick={() => (ask = 'rollback')}>Go back…</button></div>{/if}
    </section>
  {/if}

  {#if page.supported}
    <section class="panel stack">
      <h2>Automatic updates</h2>
      <label class="row"><input type="checkbox" checked={page.auto} disabled={!!busy} onchange={(e) => save({ auto: e.currentTarget.checked })} />Install updates automatically</label>
      {#if page.auto}
        <label>Install at about<select value={page.hour} disabled={!!busy} onchange={(e) => save({ hour: Number(e.currentTarget.value) })}>
          {#each { length: 24 } as _, h}<option value={h}>{String(h).padStart(2, '0')}:00</option>{/each}
        </select><small class="muted">By the server's clock{page.timeZone ? ` (${page.timeZone})` : ''}.</small></label>
        <p class="muted">Video Plus looks for a new version every day. It backs up your data, installs and starts again only when nobody has been using it for 15 minutes and nothing is recording, converting or downloading. If that hour never comes up for three days, it uses the next quiet time. A version that does not start is undone and not tried again.</p>
      {/if}
      <p class="muted">Last check: {page.checkedAt ? new Date(page.checkedAt).toLocaleString() : 'never'}. {page.result}</p>
      <p class="muted">Updates replace the Video Plus program only. FFmpeg, including the one in the Synology package and the Docker image, the tray icon, the menu bar and Android apps, and joined computers are not changed. For those, run the new installer or pull the new image.</p>
    </section>

    <form class="panel stack" onsubmit={saveToken}>
      <h2>Where updates come from</h2>
      <label class="row"><input type="checkbox" checked={page.prereleases} disabled={!!busy} onchange={(e) => save({ prereleases: e.currentTarget.checked })} />Include test versions</label>
      <label>GitHub access token<input type="password" bind:value={token} autocomplete="off" placeholder={page.hasToken ? 'Saved. Paste a new one to replace it' : ''} />
        <small class="muted">Not needed for public releases. Only add one if the releases are private.</small></label>
      <div class="row"><button disabled={!!busy || !token.trim()}>Save</button>{#if page.hasToken}<button type="button" class="quiet danger" disabled={!!busy} onclick={() => save({ token: '' })}>Remove the token</button>{/if}</div>
    </form>
  {/if}
{/if}

<style>
  .row { flex-wrap: wrap; }
  .notes { white-space: pre-wrap; overflow-wrap: anywhere; max-height: 16em; overflow: auto; font: inherit; margin: 0; }
</style>
