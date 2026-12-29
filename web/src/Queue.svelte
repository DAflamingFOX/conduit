<script lang="ts">
  import {
    ArrowDown, ArrowDownToLine, ArrowUp, ArrowUpToLine, ArrowRight, CircleAlert,
    CircleStop, ListOrdered, Plus, RotateCcw,
  } from '@lucide/svelte'
  import { action, api, app, cancelJob, retryJob } from './api.svelte'
  import { date, workerName } from './format'
  import type { Job, Snapshot } from './types'
  import Header from './Header.svelte'
  import Empty from './Empty.svelte'
  import Progress from './Progress.svelte'
  import Badge from './Badge.svelte'

  let { data }: { data: Snapshot } = $props()
  const running = $derived(data.jobs.filter(job => job.status === 'running'))
  const waiting = $derived(data.jobs.filter(job => job.status === 'queued'))
  const retryable = $derived(data.recent.filter(job => job.status === 'failed' || job.status === 'cancelled'))
  const moves = [
    { direction: 'top', icon: ArrowUpToLine, up: true },
    { direction: 'up', icon: ArrowUp, up: true },
    { direction: 'down', icon: ArrowDown, up: false },
    { direction: 'bottom', icon: ArrowDownToLine, up: false },
  ]

  function move(job: Job, direction: string) {
    return action('move', () => api(`/jobs/${job.id}/move`, { direction }), 'Queue order updated.')
  }
</script>

{#snippet details(job: Job)}
  <div class="min-w-0 flex-[1_1_220px]">
    <h3 class="break-path">{job.path}</h3>
    <p class="hint mt-1 break-path">#{job.id} · {job.workflowName} v{job.version} · {date(job.created)}</p>
    {#if job.error}<p class="mt-1 text-xs break-path text-rose-700">{job.error}</p>{/if}
  </div>
{/snippet}

{#snippet cancel(job: Job)}
  <button class="btn small danger" aria-label="Cancel job {job.id}" onclick={() => cancelJob(job.id, job.path)}><CircleStop />Cancel</button>
{/snippet}

<Header title="Queue" subtitle="{running.length} running · {waiting.length} waiting for a worker">
  <a class="btn primary" href="#libraries"><Plus />Queue files</a>
</Header>
<div class="stack">
  {#if !data.jobs.length}
    <section class="panel">
      <Empty icon={ListOrdered} title="Nothing in the queue" text="Select files in Libraries and queue a workflow, or enable automatic processing in Workflows.">
        <a href="#libraries" class="link">Browse libraries <ArrowRight size={16} /></a>
      </Empty>
    </section>
  {/if}
  {#if running.length}
    <section class="panel">
      <div class="panel-head"><h2>Running <span class="tag ml-1">{running.length}</span></h2></div>
      <div class="divide-y divide-line">
        {#each running as job (job.id)}
          <article class="row pad flex-wrap gap-4">
            {@render details(job)}
            <div class="min-w-0 flex-[1_1_150px] sm:max-w-64">
              <Progress {job} />
              <p class="hint mt-1.5 break-path">{workerName(data.workers, job.workerId)}</p>
            </div>
            {@render cancel(job)}
          </article>
        {/each}
      </div>
    </section>
  {/if}
  {#if waiting.length}
    <section class="panel">
      <div class="panel-head"><h2>Waiting <span class="tag ml-1">{waiting.length}</span></h2><p class="hint">Workers take the highest priority eligible job that fits available space.</p></div>
      {#if !data.workers.some(w => w.online && !w.paused)}
        <p class="notice mx-4 mt-4 flex-wrap"><CircleAlert size={18} />No unpaused workers online. <a class="link" href="#workers">View workers <ArrowRight size={14} /></a></p>
      {/if}
      <ol class="divide-y divide-line">
        {#each waiting as job, i (job.id)}
          <li class="pad row flex-wrap gap-3">
            <span class="grid size-8 place-items-center rounded-lg bg-slate-100 text-xs font-semibold text-slate-600">{i + 1}</span>
            {@render details(job)}
            <div class="actions gap-3">
              <div class="flex rounded-lg border border-line">
                {#each moves as item}
                  {const label = $derived(`Move job ${job.id} ${item.direction === 'top' || item.direction === 'bottom' ? 'to ' : ''}${item.direction}`)}
                  <button class="icon-btn" aria-label={label} title={label} onclick={() => move(job, item.direction)} disabled={app.pending.has('move') || (item.up ? i === 0 : i === waiting.length - 1)}>
                    <item.icon />
                  </button>
                {/each}
              </div>
              {@render cancel(job)}
            </div>
          </li>
        {/each}
      </ol>
    </section>
  {/if}
  {#if retryable.length}
    <section class="panel">
      <div class="panel-head"><h2>Recently stopped</h2><a href="#history" class="link">View history <ArrowRight size={15} /></a></div>
      <div class="divide-y divide-line">
        {#each retryable as job (job.id)}
          <article class="row pad flex-wrap gap-4">
            {@render details(job)}
            <Badge status={job.status} />
            <button class="btn small" disabled={app.pending.has(`job:${job.id}`)} onclick={() => retryJob(job.id)}><RotateCcw />Retry</button>
          </article>
        {/each}
      </div>
    </section>
  {/if}
</div>
