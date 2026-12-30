<script lang="ts">
  import { ArrowRight, Cpu, Pause, Play, Server } from '@lucide/svelte'
  import { action, api, app } from './api.svelte'
  import { date } from './format'
  import type { Snapshot, Worker } from './types'
  import Badge from './Badge.svelte'
  import Header from './Header.svelte'
  import Dialog from './Dialog.svelte'
  import Empty from './Empty.svelte'
  import Progress from './Progress.svelte'

  let { data }: { data: Snapshot } = $props()
  const assigned = $derived(new Map(data.jobs.filter(job => job.workerId && job.status === 'running').map(job => [job.workerId, job])))

  const registered = $derived(data.workers.filter(worker => worker.registered).length)
  const labels = { issue: 'Issue key', rotate: 'Rotate key', revoke: 'Revoke key' }
  let operation = $state<keyof typeof labels>()
  let workerId = $state('')
  let enrolling = $state(false)
  let token = $state('')
  let error = $state('')
  const busy = $derived(app.pending.has('credential'))

  function manage(kind: keyof typeof labels, id = '') {
    operation = kind
    workerId = id
    enrolling = !id
  }

  function close() {
    operation = undefined
    token = workerId = error = ''
  }

  function submit(event: SubmitEvent) {
    event.preventDefault()
    error = ''
    return action('credential', async () => {
      const result = await api<{ token: string }>(`/workers/${encodeURIComponent(workerId)}/credential`, { action: operation })
      if (operation === 'revoke') close()
      else token = result.token
    }, operation === 'revoke' ? 'Worker key revoked.' : '', text => error = text)
  }

  function toggle(worker: Worker) {
    return action(`worker:${worker.id}`, () => api(`/workers/${encodeURIComponent(worker.id)}/pause`, { paused: !worker.paused }),
      worker.paused ? 'Worker resumed.' : 'Worker paused. Active work will continue.')
  }
</script>

<Header title="Workers" subtitle="{data.stats.online} online · {registered} registered">
  <button class="btn primary" onclick={() => manage('issue')}>Enroll worker</button>
</Header>
<div class="stack">
  {#if data.workers.length}
    <p class="hint">Pausing prevents new assignments without interrupting active work.</p>
    {#each data.workers as worker (worker.id)}
      {const job = $derived(assigned.get(worker.id))}
      <article class="panel">
        <div class="panel-head">
          <div class="row min-w-0 gap-3">
            <span class="tile"><Server size={21} /></span>
            <div class="min-w-0 break-path">
              <div class="row flex-wrap gap-2"><h2>{worker.name}</h2>
                {#if worker.registered}<Badge status={worker.online ? 'online' : 'offline'} />{/if}
                {#if worker.paused}<Badge status="paused" />{/if}
              </div>
              <p class="hint mt-1">{worker.id} · {worker.registered ? `Last seen ${date(worker.lastSeen)}` : 'Not registered'}</p>
            </div>
          </div>
          {#if worker.registered && worker.credential === 'active'}
            <button class="btn small" disabled={app.pending.has(`worker:${worker.id}`)} onclick={() => toggle(worker)}>
              {#if worker.paused}<Play />Resume{:else}<Pause />Pause{/if}
            </button>
          {/if}
        </div>
        <div class="panel-head flex-wrap gap-2">
          <span class="tag">Key {worker.credential}</span>
          <div class="actions">
            {#if worker.credential === 'active'}
              <button class="btn small" onclick={() => manage('rotate', worker.id)}>Rotate key</button>
              <button class="btn small" onclick={() => manage('revoke', worker.id)}>Revoke key</button>
            {:else}
              <button class="btn small" onclick={() => manage('issue', worker.id)}>Issue key</button>
            {/if}
          </div>
        </div>
        {#if worker.registered}
        <div class="pad grid gap-5 sm:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
          <div>
            <div class="row mb-3"><Cpu size={16} class="text-muted" /><span class="min-w-0 break-path">{worker.hardware || 'Hardware not reported'}</span></div>
            <div class="flex flex-wrap gap-1.5">
              {#each worker.capabilities as capability}<span class="tag">{capability}</span>
              {:else}<span class="hint">No capabilities reported</span>{/each}
            </div>
          </div>
          <div>
            {#if job}
              <a class="link mb-2 justify-start text-left break-path" href="#overview/current">#{job.id} · {job.path}<ArrowRight size={14} /></a>
              <Progress {job} />
            {:else}
              <h3>No active job</h3>
              <p class="hint mt-1">{worker.credential !== 'active' ? 'Key required to reconnect' : !worker.online ? 'Waiting for reconnection' : worker.paused ? 'Not accepting assignments' : 'Waiting for assignment'}</p>
            {/if}
          </div>
        </div>
        {/if}
      </article>
    {/each}
  {:else}
    <section class="panel"><Empty icon={Server} title="No registered workers" text="Start a Conduit worker to process queued jobs. It will appear here automatically when it connects." /></section>
  {/if}
  <details class="panel pad" open={!registered}>
    <summary class="font-semibold">Connect a worker</summary>
    <ol class="mt-4 ml-5 grid list-decimal gap-3 text-sm text-slate-600">
      <li>Use the bootstrap key only for its assigned worker. Enroll each additional worker with a unique <code>WORKER_ID</code> and mount its own private key file at <code>WORKER_TOKEN_FILE</code>.</li>
      <li>Set <code>SERVER_URL</code> to the server’s address as seen by the worker. Set a descriptive <code>WORKER_NAME</code>.</li>
      <li>Mount <code>/media</code> read-only. Share only the server’s <code>/staging/incoming</code> directory for writable uploads. Give each worker its own writable <code>/cache</code>, then start it.</li>
    </ol>
  </details>
</div>

{#if operation}
  <Dialog title={token ? 'Worker key' : labels[operation]} {close} {busy}>
    {#if token}
      <p class="break-path">Save this key now for <strong>{workerId}</strong>. It will not be shown again.</p>
      <code class="my-4 block rounded bg-slate-100 p-3 break-all select-all">{token}</code>
      <p class="hint">Store it in this worker’s private WORKER_TOKEN_FILE and restart the worker. If paused, resume it after registration.</p>
      <div class="actions mt-6"><button class="btn primary" onclick={close}>Done</button></div>
    {:else}
      <form onsubmit={submit}>
        {#if enrolling}
          <label>Worker ID<input required maxlength="80" pattern="[A-Za-z0-9][A-Za-z0-9_.\-]*" spellcheck="false" autocomplete="off" bind:value={workerId} disabled={busy} /></label>
          <p class="hint mt-2">Match WORKER_ID exactly. Start with a letter or digit; dots, underscores and hyphens are also allowed.</p>
        {:else}
          <p class="break-path">Worker ID: <strong>{workerId}</strong></p>
        {/if}
        {#if operation === 'issue'}
          <p class="mt-3">Issue a private key for this worker? It will be shown only once.</p>
        {:else}
          <p class="notice mt-3">This immediately invalidates the current key, pauses a registered worker and cancels its active job. Resume and retry manually after reconnecting with a new key.</p>
        {/if}
        {#if error}<p class="error mt-3" role="alert">{error}</p>{/if}
        <div class="actions mt-6">
          <button type="button" class="btn" onclick={close} disabled={busy}>Cancel</button>
          <button class="btn {operation === 'issue' ? 'primary' : 'destructive'}" disabled={busy}>{busy ? 'Working…' : labels[operation]}</button>
        </div>
      </form>
    {/if}
  </Dialog>
{/if}
