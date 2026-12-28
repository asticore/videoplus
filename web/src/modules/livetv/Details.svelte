<script lang="ts">
  import { message } from '../../lib/api'
  import { canRecord, day, episode, record, recordSeries, time, type Programme } from './api'

  /** One programme and what can be done with it. */
  let { programme: p, channel, close }: { programme: Programme; channel: { id: number; name: string; catchupDays: number }; close: () => void } = $props()
  let dialog = $state<HTMLDialogElement>()
  let said = $state('')
  let error = $state('')
  let busy = $state(false)
  const now = Date.now()
  const on = $derived(p.start <= now && p.stop > now)
  const kept = $derived(p.start <= now && channel.catchupDays > 0 && p.start > now - channel.catchupDays * 86400_000)

  $effect(() => dialog?.showModal())
  async function run(fn: () => Promise<unknown>, done: string) {
    busy = true
    error = said = ''
    try { await fn(); said = done } catch (e) { error = message(e) }
    busy = false
  }
</script>

<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
<dialog bind:this={dialog} onclose={close} onclick={(e) => { if (e.target === dialog) dialog?.close() }} aria-labelledby="programme">
  <div class="stack">
    <div>
      <h2 id="programme">{p.title}</h2>
      {#if episode(p)}<p>{episode(p)}</p>{/if}
      <p class="muted">{channel.name} · {day(p.start)} {time(p.start)} to {time(p.stop)}{p.repeat ? ' · Repeat' : ''}</p>
    </div>
    {#if p.description}<p class="break">{p.description}</p>{/if}
    <div class="row">
      {#if on}<a class="button primary" href="/livetv/watch/{channel.id}">Watch live</a>{/if}
      {#if kept}<a class={['button', { primary: !on }]} href="/livetv/watch/{channel.id}?programme={p.id}">{on ? 'Start over' : 'Watch'}</a>{/if}
      {#if canRecord() && p.stop > now}
        <button disabled={busy} onclick={() => run(() => record(channel.id, p.id), 'It will be recorded.')}>Record</button>
        <button disabled={busy} onclick={() => run(() => recordSeries(channel.id, p.title, false), 'Every programme with this title on this channel will be recorded.')}>Record series</button>
      {/if}
      <button class="quiet" onclick={() => dialog?.close()}>Close</button>
    </div>
    {#if said}<p role="status">{said} <a class="link" href="/livetv/recordings">See recordings</a></p>{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </div>
</dialog>

<style>
  dialog { width: min(560px, calc(100% - 24px)); border: 1px solid var(--line); border-radius: 14px; padding: 24px; background: var(--panel); color: var(--text); }
  dialog::backdrop { background: rgb(0 0 0 / 0.6); }
  .link { text-decoration: underline; }
</style>
