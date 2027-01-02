<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { listen, screenName } from './listen'

  type State = { hasKey: boolean; screens: string[] }

  let info = $state<State | null>(null)
  let name = $state(screenName())
  let listening = $state(!!screenName())
  let key = $state('')
  let error = $state('')

  const load = () => get<State>('/api/voice/state').then((s) => (info = s), (e) => (error = message(e)))
  void load()

  function toggle(on: boolean) {
    name = name.trim() || 'This screen'
    listening = on
    listen(on ? name : '')
    setTimeout(load, 1000)
  }

  async function run(fn: () => Promise<unknown>) {
    error = ''
    try { await fn(); await load() } catch (e) { error = message(e) }
  }
  const make = () => run(async () => { key = (await api<{ key: string }>('POST', '/api/voice/key')).key })
  const remove = () => run(async () => { await api('DELETE', '/api/voice/key'); key = '' })

  const origin = window.location.origin
  const skill = JSON.stringify({
    interactionModel: {
      languageModel: {
        invocationName: 'video plus',
        intents: [
          { name: 'PlayIntent', slots: [{ name: 'title', type: 'AMAZON.SearchQuery' }], samples: ['play {title}', 'to play {title}', 'watch {title}', 'put on {title}'] },
          ...['PauseIntent', 'ResumeIntent', 'StopIntent', 'CancelIntent', 'HelpIntent', 'NavigateHomeIntent'].map((n) => ({ name: `AMAZON.${n}`, samples: [] })),
        ],
        types: [],
      },
    },
  }, null, 2)
</script>

<div class="stack">
  <h1>Voice control</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}

  <section class="panel stack">
    <h2>This screen</h2>
    <p>Turn this on for each browser or TV app that voice commands should play on. Keep Video Plus open there.</p>
    <label>Name <input bind:value={name} maxlength="60" placeholder="Living room" disabled={listening} /></label>
    <label><input type="checkbox" checked={listening} onchange={(e) => toggle(e.currentTarget.checked)} /> Play voice commands here</label>
    {#if info?.screens.length}<p>Listening now: {info.screens.join(', ')}. A command goes to the last one unless it names another.</p>{/if}
  </section>

  <section class="panel stack">
    <h2>Your voice key</h2>
    <p>Alexa and other systems use this key to act as you. It can only play, pause and stop.</p>
    <div>
      <button onclick={make}>{info?.hasKey ? 'Replace key' : 'Make a key'}</button>
      {#if info?.hasKey}<button onclick={remove}>Remove key</button>{/if}
    </div>
    {#if key}
      <p>Copy these now. They are not shown again.</p>
      <label>Key <input readonly value={key} onfocus={(e) => e.currentTarget.select()} /></label>
      <label>Alexa endpoint <input readonly value={`${origin}/api/voice/alexa/${key}`} onfocus={(e) => e.currentTarget.select()} /></label>
    {/if}
  </section>

  <section class="panel stack">
    <h2>Alexa</h2>
    <p>Your server needs an https address that Alexa can reach, on port 443. You make a private skill once. It needs no certification.</p>
    <ol>
      <li>Open <a href="https://developer.amazon.com/alexa/console/ask" target="_blank" rel="noopener">the Alexa developer console</a>, signed in with the Amazon account your speakers use.</li>
      <li>Create a skill: name it Video Plus, choose the Custom model, and host it yourself.</li>
      <li>In the JSON Editor, paste the text below, then save and build.</li>
      <li>Under Endpoint, choose HTTPS, paste the Alexa endpoint above, and choose the certificate option that matches your address.</li>
      <li>Under Test, set testing to Development.</li>
    </ol>
    <textarea readonly rows="8" value={skill} onfocus={(e) => e.currentTarget.select()}></textarea>
    <p>Then say “Alexa, ask Video Plus to play Heat”, or to pause, resume or stop.</p>
  </section>

  <section class="panel stack">
    <h2>Google Home, Home Assistant and shortcuts</h2>
    <p>Google does not let new apps take spoken titles on its speakers. Anything that can send a web request can still control your screens, such as a Home Assistant script that Google Home starts by name.</p>
    <pre>curl {origin}/api/voice/command \
  -H "Authorization: Bearer YOUR_KEY" \
  -H "Content-Type: application/json" \
  -d '&#123;"action":"play","title":"Heat"&#125;'</pre>
    <p>The action is play, pause, resume or stop. Add "screen" to choose one by name.</p>
  </section>
</div>
