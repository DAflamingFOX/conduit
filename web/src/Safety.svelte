<script lang="ts">
  import { action, api, app, message } from './api.svelte'
  import { bytes, date } from './format'
  import { Page } from './page.svelte'
  import type { Capacity, SafetyEvent, SafetyStatus, Snapshot } from './types'
  import Header from './Header.svelte'
  import PageBar from './PageBar.svelte'

  let { data, page, history }: { data: Snapshot; page: string; history: boolean } = $props()
  const revision = $derived(data.safetyRevision)
  const events = new Page<SafetyEvent>(() => history ? '/safety/events' : '', () => String(revision))
  const drain = (event: SafetyEvent) => event.scope === 'server' && event.subject === 'drain'
  const paused = $derived(data.holds.some(drain))
  const detailed = $derived(history || ['workers', 'overview', 'queue'].includes(page))
  let status = $state.raw<SafetyStatus>()
  let error = $state('')

  // Mounted volumes can change without a job or settings transition.
  $effect(() => {
    void revision
    const controller = new AbortController()
    let timer: number
    async function sample() {
      try {
        const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(10000)])
        const result = await api<SafetyStatus>('/safety', undefined, 'GET', signal)
        if (controller.signal.aborted) return
        status = result
        error = ''
      } catch (err) {
        if (controller.signal.aborted) return
        status = undefined
        error = message(err)
      }
      timer = window.setTimeout(sample, 10000)
    }
    sample()
    return () => { controller.abort(); clearTimeout(timer) }
  })

  function space(c: Capacity) {
    if (!c.healthy || !c.total) return c.reason || 'Unavailable'
    return `${bytes(c.available)} of ${bytes(c.total)} free`
  }

  function toggleDrain() {
    return action('drain', () => api('/safety/hold', { paused: !paused }), paused ? 'Server drain ended.' : 'Server draining. Active work will continue.')
  }

  function resume(event: SafetyEvent) {
    return action(`resume:${event.id}`, () => api('/safety/resume', { scope: event.scope, id: event.subject }), 'Safety hold cleared. Manual pauses are unchanged.')
  }
</script>

{#if history}
  <Header title="Safety events" subtitle="Check storage and resolve the cause before clearing a hold.">
    <a href="#settings" class="btn">Safety settings</a>
  </Header>
  <section class="panel mb-5">
    <div class="panel-head">
      <h2>Server drain · {paused ? 'On' : 'Off'}</h2>
      <button class="btn small" disabled={app.pending.has('drain')} onclick={toggleDrain}>{paused ? 'End drain' : 'Drain server'}</button>
    </div>
    <p class="hint pad">Drain lets active jobs finish but prevents new assignments, installations and automatic scans until you end it, even after a restart. Ending drain does not clear safety holds or worker pauses.</p>
  </section>
{/if}

{#if data.holds.length || error || (status && (!status.media.healthy || !status.stage.healthy))}
  <div class="notice mb-5 flex-wrap" role="status">
    <div class="min-w-0 grow break-path">
      {#if error}<p>Storage health unavailable: {error}</p>{/if}
      {#if status && !status.media.healthy}<p>Media: {space(status.media)}</p>{/if}
      {#if status && !status.stage.healthy}<p>Staging: {space(status.stage)}</p>{/if}
      {#each data.holds as hold (hold.id)}
        <div class="row flex-wrap py-1">
          <p class="min-w-0 grow"><strong>{hold.scope} {hold.subject}</strong> · {hold.reason}</p>
          {#if history && !drain(hold)}
            <button class="btn small" aria-label="Resume {hold.scope} {hold.subject}" disabled={app.pending.has(`resume:${hold.id}`)} onclick={() => resume(hold)}>Resume</button>
          {/if}
        </div>
      {/each}
    </div>
    {#if !history}<a class="link" href="#settings/safety">Review safety events</a>{/if}
  </div>
{/if}

{#if detailed}
  <section class="panel mb-5 px-4 py-3 text-[13px]">
    <div class="row flex-wrap justify-between">
      <h2>Storage &amp; safety</h2>
      {#if !history}<a class="link" href="#settings/safety">Drain &amp; events</a>{/if}
    </div>
    {#if status}
      <p class="mt-2 break-path">Media: {space(status.media)} · Staging: {space(status.stage)}</p>
      <p class="hint">{status.markers ? 'Mount markers configured' : 'Local mode · staging only'} · Minimum free: {data.safety.freePercent}% · Cache floor: {data.safety.cacheFloorGB} GB</p>
    {:else if !error}<p class="hint">Checking storage…</p>{/if}
    {#each data.workers.filter(worker => worker.registered) as worker (worker.id)}
      <div class="mt-2 border-t border-line pt-2 break-path">
        <strong>{worker.name}</strong> · {worker.online ? 'Online' : 'Offline'}
        {#if !worker.capabilities.includes('conduit.safety.v1')}
          <span class="text-amber-800"> · Upgrade required for safety checks</span>
        {:else if worker.measured}
          {const reading = $derived(worker.admission)}
          <span class="hint"> · Last measured {date(worker.measured)}</span>
          <p>Media: {reading.mediaHealthy ? 'Healthy' : 'Unavailable'} · Cache: {space(reading.cache)} · Incoming: {space(reading.incoming)}</p>
        {:else} · No storage measurement{/if}
        {#if worker.blocked}<p class="text-amber-800">{worker.blocked}</p>{/if}
      </div>
    {/each}
  </section>
{/if}

{#if history}
  <section class="panel">
    <div class="panel-head"><h2>Event history</h2></div>
    <div class="divide-y divide-line">
      {#each events.items as event (event.id)}
        <article class="pad break-path">
          <h3>{event.scope} {event.subject} · {event.kind}</h3>
          <p>{event.reason}</p>
          <p class="hint">{date(event.created)}{#if event.cleared} · Cleared {date(event.cleared)}{/if}</p>
        </article>
      {:else}
        {#if !events.loading && !events.error}<p class="hint pad">No safety events recorded.</p>{/if}
      {/each}
    </div>
    <PageBar page={events} />
  </section>
{/if}
