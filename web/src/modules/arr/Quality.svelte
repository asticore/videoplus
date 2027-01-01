<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { language } from '../../lib/format'
  import Docs from './Docs.svelte'
  import Sizes from './Sizes.svelte'
  import TryName from './TryName.svelte'
  import { split, words, type Condition, type Delay, type Format, type GuideProfile, type Indexer, type Kind, type Overview, type Profile, type Rule } from './types'

  let kinds = $state<Kind[]>([])
  let formats = $state<Format[]>([])
  let sources = $state<Indexer[]>([])
  get<Overview>('/api/arr/overview').then((o) => (kinds = o.kinds), () => {})
  get<Indexer[]>('/api/arr/indexers').then((l) => (sources = l), () => {})

  // TRaSH Guides profiles. Adding one changes the profile list above, so that list is shown again.
  let guides = $state<GuideProfile[]>([])
  let guideError = $state('')
  let guideBusy = $state<string | null>(null)
  let guideRound = $state(0)
  const loadGuides = () => get<GuideProfile[]>('/api/arr/guides').then((g) => (guides = g))
  loadGuides().catch((e) => (guideError = message(e)))
  async function addGuide(g: GuideProfile) {
    guideBusy = g.id
    guideError = ''
    try {
      await api('POST', `/api/arr/guides/${g.id}`)
      await loadGuides()
      guideRound++
    } catch (e) {
      guideError = message(e)
    }
    guideBusy = null
  }
  const kindName = (id: string) => kinds.find((k) => k.id === id)?.name ?? id

  let profiles = $state<Profile[]>([])
  // Qualities in one step count as equal, so neither is replaced by the other.
  function join(p: Profile, name: string) {
    const i = p.steps.findIndex((s) => s.name === name)
    if (i < 1) return
    const [low, high] = [p.steps[i - 1], p.steps[i]]
    const qualities = [...low.qualities, ...high.qualities]
    const s = { name: qualities.join(' / '), qualities, allowed: low.allowed || high.allowed }
    if (p.cutoff === low.name || p.cutoff === high.name) p.cutoff = s.name
    p.steps.splice(i - 1, 2, s)
  }
  function part(p: Profile, name: string) {
    const i = p.steps.findIndex((s) => s.name === name)
    const s = p.steps[i]
    p.steps.splice(i, 1, ...s.qualities.map((q) => ({ name: q, qualities: [q], allowed: s.allowed })))
    if (p.cutoff === name) p.cutoff = s.qualities[s.qualities.length - 1]
  }

  // Custom formats as text, in the form the other apps read and write too.
  let round = $state(0)
  let text = $state('')
  let forKind = $state('')
  let sharing = $state('')
  let formatError = $state('')
  let formatSaid = $state('')
  async function bring() {
    formatError = formatSaid = ''
    try {
      const names = await api<string[]>('POST', '/api/arr/formats/import', { kind: forKind || kinds[0].id, text })
      formatSaid = `Added ${words(names)}.`
      text = sharing = ''
      round++
    } catch (e) { formatError = message(e) }
  }
  function save(name: string, list: Format[]) {
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([JSON.stringify(list.map((f) => ({ name: f.name, conditions: f.conditions, inNames: f.inNames })), null, 2)], { type: 'application/json' }))
    a.download = name
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 1000)
  }

  const newProfile = (k: Kind | undefined): Profile => ({ id: 0, name: '', kind: k?.id ?? '', steps: (k?.qualities ?? []).map((q) => ({ name: q.name, qualities: [q.name], allowed: false })), upgrades: true, cutoff: '', scores: {}, minScore: 0, cutoffScore: 10000, minStep: 1, language: 'any', guide: '' })
  const newCondition = (): Condition => ({ name: '', type: 'title', value: '', negate: false, required: false })
  const best = (p: Profile) => [...p.steps].reverse()
  function move(p: Profile, name: string, by: number) {
    const i = p.steps.findIndex((s) => s.name === name)
    if (i + by < 0 || i + by >= p.steps.length) return
    const [s] = p.steps.splice(i, 1)
    p.steps.splice(i + by, 0, s)
  }
  const types: Record<string, [string, string]> = {
    title: ['Release name', 'A pattern, such as \\bREMUX\\b'], edition: ['Edition', 'A pattern'], group: ['Release group', 'A pattern'], source: ['Where it comes from', 'web, webrip, bluray, tv or dvd'],
    resolution: ['Resolution', '2160, 1080, 720 or 480'], modifier: ['Kind of copy', 'remux, disk or raw'], language: ['Language', 'en, de or original'], size: ['Size in GB', '5-20'], year: ['Year', '1990-2005'],
    flag: ['Flag of the source', 'freeleech or repack'], pack: ['Episodes in it', 'single, multi or season'],
  }
</script>

<section class="panel stack">
  <h2>Quality profiles</h2>
  <p class="muted">A profile says what is good enough, and when to stop looking for something better.</p>
  {#key guideRound}
  <Docs path="profiles" one="a profile" empty="No profiles." name={(p: Profile) => p.name} detail={(p) => [kinds.find((k) => k.id === p.kind)?.name, p.upgrades ? `up to ${p.cutoff}` : 'no upgrades'].filter(Boolean).join(' · ')} blank={() => newProfile(kinds[0])} show={(p: Profile) => !kinds.length || kinds.some((k) => k.id === p.kind)} changed={(l: Profile[]) => (profiles = l)}>
    {#snippet start(open)}
      <div class="row">{#each kinds as k (k.id)}<button onclick={() => open(newProfile(k))}>Add a profile for {k.name.toLowerCase()}</button>{/each}
        {#if profiles.length}<select class="fit" aria-label="Copy a profile" onchange={(e) => { const p = profiles.find((x) => x.id === Number(e.currentTarget.value)); e.currentTarget.value = ''; if (p) open({ ...p, id: 0, name: `${p.name} copy`, guide: '' }) }}><option value="">Copy a profile…</option>{#each profiles.filter((p) => kinds.some((k) => k.id === p.kind)) as p (p.id)}<option value={p.id}>{p.name} ({kindName(p.kind)})</option>{/each}</select>{/if}
      </div>
    {/snippet}
    {#snippet form(p)}
      {#if p.guide}<p class="muted">This profile follows TRaSH Guides. Your changes stay until the next update.</p>{/if}
      <label>Name<input bind:value={p.name} required /></label>
      <fieldset>
        <legend>What to accept, best first</legend>
        <ul class="steps">
          {#each best(p) as s, i (s.name)}
            <li>
              <label class="check"><input type="checkbox" bind:checked={s.allowed} />{s.name}</label>
              <span>{#if s.qualities.length > 1}<button type="button" class="quiet" aria-label="Split {s.name}" onclick={() => part(p, s.name)}>Split</button>{/if}{#if i < p.steps.length - 1}<button type="button" class="quiet" title="Count it as equal to the one below" aria-label="Join {s.name} with the one below" onclick={() => join(p, s.name)}>Join</button>{/if}<button type="button" class="quiet" aria-label="Move {s.name} up" onclick={() => move(p, s.name, 1)}>↑</button><button type="button" class="quiet" aria-label="Move {s.name} down" onclick={() => move(p, s.name, -1)}>↓</button></span>
            </li>
          {/each}
        </ul>
        <small class="muted">Join counts a quality as equal to the one below it, so that one does not replace the other.</small>
      </fieldset>
      <label class="check"><input type="checkbox" bind:checked={p.upgrades} />Replace a file when something better appears</label>
      {#if p.upgrades}<label>Stop at<select bind:value={p.cutoff}>{#each best(p).filter((s) => s.allowed) as s (s.name)}<option value={s.name}>{s.name}</option>{/each}</select></label>{/if}
      <label>Language
        <select bind:value={p.language}><option value="any">Any</option><option value="original">The original one</option>{#each ['en', 'de', 'fr', 'es', 'it', 'nl', 'pt', 'pl', 'sv', 'da', 'no', 'fi', 'ja', 'ko', 'zh', 'hi', 'ru', 'tr'] as l (l)}<option value={l}>{language(l)}</option>{/each}</select></label>
      {#if formats.length}
        <details open={Object.values(p.scores).some(Boolean)}>
          <summary>Points for custom formats</summary>
          <div class="stack">
            <p class="muted">Among releases of the same quality, the one with the most points wins. Negative points make a release less wanted.</p>
            <div class="pair">
              {#each formats as f (f.id)}<label>{f.name}<input type="number" value={p.scores[f.name] ?? 0} onchange={(e) => (p.scores[f.name] = Number(e.currentTarget.value) || 0)} /></label>{/each}
            </div>
            <div class="pair">
              <label>Refuse below this many points<input type="number" bind:value={p.minScore} /></label>
              <label>Stop upgrading at this many points<input type="number" bind:value={p.cutoffScore} /></label>
              <label>An upgrade has to add at least<input type="number" min="1" bind:value={p.minStep} /></label>
            </div>
          </div>
        </details>
      {/if}
    {/snippet}
  </Docs>
  {/key}
</section>

<section class="panel stack">
  <h2>Custom formats</h2>
  <p class="muted">Recognise releases by their name, group, size and more. Give them points in a profile.</p>
  {#key round}
  <Docs path="formats" one="a custom format" empty="No custom formats." name={(f: Format) => f.name} detail={(f) => [f.guide ? 'TRaSH Guides' : '', `${f.conditions.length} ${f.conditions.length === 1 ? 'condition' : 'conditions'}`].filter(Boolean).join(' · ')} blank={(): Format => ({ id: 0, name: '', conditions: [newCondition()], inNames: false, guide: '' })} changed={(l: Format[]) => (formats = l)}>
    {#snippet start(open)}
      <div class="row">
        <button onclick={() => open({ id: 0, name: '', conditions: [newCondition()], inNames: false, guide: '' })}>Add a custom format</button>
        {#if formats.length}<select class="fit" aria-label="Copy a custom format" onchange={(e) => { const f = formats.find((x) => x.id === Number(e.currentTarget.value)); e.currentTarget.value = ''; if (f) open({ ...f, id: 0, name: `${f.name} copy`, guide: '' }) }}><option value="">Copy one…</option>{#each formats as f (f.id)}<option value={f.id}>{f.name}</option>{/each}</select>{/if}
        <button class="quiet" aria-expanded={sharing === 'in'} onclick={() => (sharing = sharing ? '' : 'in')}>Import</button>
        {#if formats.length}<select class="fit" aria-label="Export" onchange={(e) => { const v = e.currentTarget.value; e.currentTarget.value = ''; if (v === 'all') save('custom-formats.json', formats); else if (v) save(`${v}.json`, formats.filter((f) => f.name === v)) }}><option value="">Export…</option><option value="all">All of them</option>{#each formats as f (f.id)}<option value={f.name}>{f.name}</option>{/each}</select>{/if}
      </div>
    {/snippet}
    {#snippet form(f)}
      <label>Name<input bind:value={f.name} required /></label>
      <p class="muted">Of each type, at least one condition has to be true. Required ones always have to be.</p>
      {#each f.conditions as c, i (i)}
        <fieldset class="cond">
          <div class="pair">
            <label>Looks at<select bind:value={c.type}>{#each Object.entries(types) as [id, [name]] (id)}<option value={id}>{name}</option>{/each}</select></label>
            <label>Is<input bind:value={c.value} placeholder={types[c.type]?.[1]} required /></label>
          </div>
          <div class="row">
            <label class="check"><input type="checkbox" bind:checked={c.negate} />Must not be</label>
            <label class="check"><input type="checkbox" bind:checked={c.required} />Required</label>
            <button type="button" class="quiet" onclick={() => f.conditions.splice(i, 1)}>Remove</button>
          </div>
        </fieldset>
      {/each}
      <div><button type="button" onclick={() => f.conditions.push(newCondition())}>Add a condition</button></div>
      <label class="check"><input type="checkbox" bind:checked={f.inNames} />Put its name in file names, where the pattern has {'{Custom Formats}'}</label>
    {/snippet}
  </Docs>
  {/key}
  {#if formatSaid}<p role="status">{formatSaid}</p>{/if}
  {#if sharing}
    <form class="stack" onsubmit={(e) => { e.preventDefault(); void bring() }}>
      <label>Paste what Sonarr, Radarr, TRaSH Guides or Video Plus exported<textarea rows="6" bind:value={text} required></textarea></label>
      <label>It was made for<select bind:value={() => forKind || kinds[0]?.id, (v) => (forKind = v)}>{#each kinds as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select></label>
      {#if formatError}<p class="error" role="alert">{formatError}</p>{/if}
      <div class="row"><button class="primary" disabled={!text.trim()}>Import</button><button type="button" class="quiet" onclick={() => (sharing = '')}>Cancel</button></div>
    </form>
  {/if}
</section>

<section class="panel stack">
  <h2>Size limits</h2>
  <p class="muted">Releases outside these limits are refused. In MB per minute of running time. 0 is no limit.</p>
  <details><summary>Show the limits</summary><Sizes {kinds} /></details>
</section>

<section class="panel stack">
  <h2>Try a release name</h2>
  <p class="muted">See what Video Plus reads from a name, and what it would be used for.</p>
  <TryName {kinds} />
</section>

<section class="panel stack">
  <h2>Words that must or must not appear</h2>
  <Docs path="rules" one="a rule" empty="No rules." name={(r: Rule) => r.name || words([...r.required, ...r.ignored])} detail={(r) => [r.enabled ? '' : 'Switched off', r.required.length ? `Must have ${words(r.required)}` : '', r.ignored.length ? `Must not have ${words(r.ignored)}` : ''].filter(Boolean).join(' · ')} blank={(): Rule => ({ id: 0, name: '', enabled: true, required: [], ignored: [], indexer: 0, tags: [] })}>
    {#snippet form(r)}
      <label>Name<input bind:value={r.name} /></label>
      <label>At least one of these words<input value={words(r.required)} onchange={(e) => (r.required = split(e.currentTarget.value))} placeholder="Separated by commas" /></label>
      <label>None of these words<input value={words(r.ignored)} onchange={(e) => (r.ignored = split(e.currentTarget.value))} placeholder="Separated by commas" /></label>
      <label>For source<select bind:value={r.indexer}><option value={0}>All of them</option>{#each sources as s (s.id)}<option value={s.id}>{s.name}</option>{/each}</select></label>
      <label>Only for titles with one of these tags<input value={words(r.tags)} onchange={(e) => (r.tags = split(e.currentTarget.value))} /></label>
      <label class="check"><input type="checkbox" bind:checked={r.enabled} />Use this rule</label>
    {/snippet}
  </Docs>
</section>

<section class="panel stack">
  <h2>Waiting for a better release</h2>
  <p class="muted">The first release is rarely the best one. A delay gives better ones time to appear.</p>
  <Docs path="delays" one="a delay" empty="Releases are downloaded as soon as they are found." name={(d: Delay) => (d.tags.length ? `Titles tagged ${words(d.tags)}` : 'All titles')} detail={(d) => `Usenet ${d.usenet} min, torrents ${d.torrent} min${d.prefer ? `, ${d.prefer === 'usenet' ? 'Usenet' : 'torrents'} preferred` : ''}`} blank={(): Delay => ({ id: 0, prefer: '', usenet: 0, torrent: 0, noTop: false, tags: [] })}>
    {#snippet form(d)}
      <div class="pair">
        <label>Wait for torrents, in minutes<input type="number" min="0" bind:value={d.torrent} /></label>
        <label>Wait for Usenet, in minutes<input type="number" min="0" bind:value={d.usenet} /></label>
        <label>Prefer<select bind:value={d.prefer}><option value="">Neither</option><option value="usenet">Usenet</option><option value="torrent">Torrents</option></select></label>
      </div>
      <label class="check"><input type="checkbox" bind:checked={d.noTop} />Also wait when it is already the best quality</label>
      <label>Only for titles with one of these tags. Empty is for all others<input value={words(d.tags)} onchange={(e) => (d.tags = split(e.currentTarget.value))} /></label>
    {/snippet}
  </Docs>
</section>

<section class="panel stack">
  <h2>TRaSH Guides profiles</h2>
  <p class="muted">Add a ready-made quality profile, with its custom formats and points, from the TRaSH Guides. Adding it again updates it. Your own changes to it stay until the next update.</p>
  {#if guideError}<p class="error" role="alert">{guideError}</p>{/if}
  {#if guides.length}
    <ul class="list">
      {#each guides as g (g.kind + g.id)}
        <li>
          <div class="grow">
            <strong>{g.name}</strong>
            <small class="muted">{kindName(g.kind)}{g.about ? ` · ${g.about}` : ''}{g.profileId ? ' · Added' : ''}</small>
          </div>
          <button aria-label="{g.profileId ? 'Update' : 'Add'} {g.name}" disabled={guideBusy !== null} onclick={() => addGuide(g)}>
            {guideBusy === g.id ? 'One moment...' : g.profileId ? 'Update' : 'Add'}
          </button>
        </li>
      {/each}
    </ul>
  {:else if !guideError}
    <p class="muted">No TRaSH Guides profiles to show.</p>
  {/if}
</section>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  fieldset { border: 0; margin: 0; padding: 0; min-width: 0; }
  legend { padding: 0; margin-bottom: 4px; }
  .steps { list-style: none; margin: 0; padding: 0; max-height: 420px; overflow: auto; border: 1px solid var(--line); border-radius: var(--radius); }
  .steps li { display: flex; justify-content: space-between; align-items: center; padding: 0 4px 0 12px; }
  .steps li + li { border-top: 1px solid var(--line); }
  .steps button { padding: 0 12px; }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 16px; align-items: end; }
  .cond { border-left: 3px solid var(--line); padding-left: 16px; }
  .fit { width: auto; max-width: 100%; }
  textarea { width: 100%; padding: 12px; border: 1px solid var(--line); border-radius: var(--radius); background: var(--bg); color: inherit; font: inherit; }
  summary { cursor: pointer; padding: 10px 0; }
</style>
