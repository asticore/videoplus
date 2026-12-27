<script lang="ts">
  import Docs from './Docs.svelte'
  import type { Notifier } from './types'
  import { noticeNames } from './words'

  const kinds: Record<string, string> = { discord: 'Discord', telegram: 'Telegram', email: 'Email', ntfy: 'ntfy', pushover: 'Pushover', slack: 'Slack', webhook: 'Webhook' }
  const blank = (kind: string): Notifier => ({ id: 0, name: kinds[kind], kind, enabled: true, events: ['imported', 'attention', 'health'], url: kind === 'ntfy' ? 'https://ntfy.sh' : '', token: '', target: '', host: '', from: '', username: '', password: '' })
</script>

<section class="panel stack">
  <p class="muted">Get a message when something new is ready, or when a download needs you.</p>
  <Docs path="notifiers" one="a notice" empty="No notices yet." name={(x: Notifier) => x.name} detail={(x) => (x.enabled ? x.events.map((e) => noticeNames[e] ?? e).join(', ') : 'Switched off')} blank={() => blank('webhook')} tests>
    {#snippet start(open)}
      <h2>Send notices to</h2>
      <div class="row">{#each Object.entries(kinds) as [id, name] (id)}<button onclick={() => open(blank(id))}>{name}</button>{/each}</div>
    {/snippet}
    {#snippet form(x)}
      <h2>{kinds[x.kind]}</h2>
      <label>Name<input bind:value={x.name} /></label>
      {#if x.kind === 'discord' || x.kind === 'slack' || x.kind === 'webhook'}<label>{x.kind === 'webhook' ? 'Address' : 'Webhook address'}<input type="text" autocomplete="off" bind:value={x.url} required /></label>{/if}
      {#if x.kind === 'telegram'}<label>Bot token, from @BotFather<input type="password" autocomplete="off" bind:value={x.token} required /></label><label>Chat id<input bind:value={x.target} required /></label>{/if}
      {#if x.kind === 'pushover'}<label>Application token<input type="password" autocomplete="off" bind:value={x.token} required /></label><label>User key<input bind:value={x.target} required /></label>{/if}
      {#if x.kind === 'ntfy'}<label>Server<input bind:value={x.url} required /></label><label>Topic<input bind:value={x.target} required /></label><label>Access token, if it needs one<input type="password" autocomplete="off" bind:value={x.token} /></label>{/if}
      {#if x.kind === 'email'}
        <label>Mail server<input bind:value={x.host} placeholder="smtp.example.com:587" required /></label>
        <label>From<input type="email" bind:value={x.from} required /></label>
        <label>To<input type="email" bind:value={x.target} required /></label>
        <label>User name<input autocomplete="off" bind:value={x.username} /></label>
        <label>Password<input type="password" autocomplete="off" bind:value={x.password} /></label>
      {/if}
      <fieldset>
        <legend>Tell me when</legend>
        {#each Object.entries(noticeNames) as [id, name] (id)}
          <label class="check"><input type="checkbox" checked={x.events.includes(id)} onchange={(e) => (x.events = e.currentTarget.checked ? [...x.events, id] : x.events.filter((v) => v !== id))} />{name}</label>
        {/each}
      </fieldset>
      <label class="check"><input type="checkbox" bind:checked={x.enabled} />Send these notices</label>
    {/snippet}
  </Docs>
</section>

<style>
  fieldset { border: 0; margin: 0; padding: 0; min-width: 0; }
  legend { padding: 0; }
</style>
