<script lang="ts">
  import { ArrowRight, Cpu, Pause, Play, Server } from '@lucide/svelte'
  import { action, api, app } from './api.svelte'
  import { date } from './format'
  import type { Snapshot, Worker } from './types'
  import Badge from './Badge.svelte'
  import Header from './Header.svelte'
  import Empty from './Empty.svelte'
  import Progress from './Progress.svelte'

  let { data }: { data: Snapshot } = $props()
  const assigned = $derived(new Map(data.jobs.filter(job => job.workerId && job.status === 'running').map(job => [job.workerId, job])))

  function toggle(worker: Worker) {
    return action(`worker:${worker.id}`, () => api(`/workers/${encodeURIComponent(worker.id)}/pause`, { paused: !worker.paused }),
      worker.paused ? 'Worker resumed.' : 'Worker paused. Active work will continue.')
  }
</script>

<Header title="Workers" subtitle="{data.stats.online} online · {data.workers.length} registered" />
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
                <Badge status={worker.online ? 'online' : 'offline'} />
                {#if worker.paused}<Badge status="paused" />{/if}
              </div>
              <p class="hint mt-1">{worker.id} · Last seen {date(worker.lastSeen)}</p>
            </div>
          </div>
          <button class="btn small" disabled={app.pending.has(`worker:${worker.id}`)} onclick={() => toggle(worker)}>
            {#if worker.paused}<Play />Resume{:else}<Pause />Pause{/if}
          </button>
        </div>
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
              <a class="link mb-2 justify-start text-left break-path" href="#queue">#{job.id} · {job.path}<ArrowRight size={14} /></a>
              <Progress {job} />
            {:else}
              <h3>No active job</h3>
              <p class="hint mt-1">{!worker.online ? 'Waiting for reconnection' : worker.paused ? 'Not accepting assignments' : 'Ready for compatible jobs'}</p>
            {/if}
          </div>
        </div>
      </article>
    {/each}
  {:else}
    <section class="panel"><Empty icon={Server} title="No registered workers" text="Start a Conduit worker to process queued jobs. It will appear here automatically when it connects." /></section>
  {/if}
  <details class="panel pad" open={!data.workers.length}>
    <summary class="font-semibold">Connect a worker</summary>
    <ol class="mt-4 ml-5 grid list-decimal gap-3 text-sm text-slate-600">
      <li>Set <code>SERVER_URL</code> to the server’s address as seen by the worker. Use the server’s credential via <code>WORKER_TOKEN_FILE</code> or <code>WORKER_TOKEN</code>.</li>
      <li>Give the worker a unique <code>WORKER_ID</code> and a descriptive <code>WORKER_NAME</code>.</li>
      <li>Mount <code>/media</code> read-only. Share only the server’s <code>/staging/incoming</code> directory for writable uploads. Give each worker its own writable <code>/cache</code>, then start it.</li>
    </ol>
  </details>
</div>
