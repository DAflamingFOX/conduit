<script lang="ts">
  import {
    ArrowDown, ArrowDownToLine, ArrowUp, ArrowUpToLine, CircleAlert, CircleCheck, CircleStop,
    Files, ListVideo, Server,
  } from '@lucide/svelte'
  import type { Job, Snapshot } from './types'
  import { action, api, app, cancelJob } from './api.svelte'
  import { bytes, count, date, workerName } from './format'
  import Header from './Header.svelte'
  import Progress from './Progress.svelte'
  import Empty from './Empty.svelte'
  import Pager from './Pager.svelte'
  import JobHistory from './JobHistory.svelte'
  import WorkerUsagePanel from './WorkerUsagePanel.svelte'
  import { pageSize } from './page.svelte'

  let { data, section }: { data: Snapshot; section?: string } = $props()
  const tabs = ['current', 'upcoming', 'finished', 'failed', 'cancelled'] as const
  type Tab = (typeof tabs)[number]
  const tab = $derived<Tab>(tabs.includes(section as Tab) ? section as Tab : 'current')
  const stats = $derived(data.stats)
  const running = $derived(data.jobs.filter(job => job.status === 'running'))
  const queued = $derived(data.jobs.filter(job => job.status === 'queued'))
  const registered = $derived(data.workers.filter(worker => worker.registered))
  const today = new Intl.DateTimeFormat(undefined, { dateStyle: 'full' }).format(new Date())
  const metrics = $derived([
    { title: 'Indexed files', value: stats.files, detail: `${bytes(stats.bytes)} in ${data.libraries.length} ${data.libraries.length === 1 ? 'library' : 'libraries'}`, icon: Files, colors: 'bg-teal-50 text-teal-700', path: 'libraries' },
    { title: 'Active jobs', value: stats.running + stats.queued, detail: `${count(stats.running)} running · ${count(stats.queued)} queued`, icon: ListVideo, colors: 'bg-blue-50 text-blue-600', path: 'overview/current' },
    { title: 'Workers online', value: stats.online, detail: `${registered.length} registered`, icon: Server, colors: 'bg-violet-50 text-violet-600', path: 'workers' },
    { title: 'Successful jobs', value: stats.succeeded, detail: `${count(stats.failed)} failed · ${count(stats.cancelled)} cancelled`, icon: CircleCheck, colors: 'bg-emerald-50 text-emerald-700', path: 'overview/finished' },
  ])
  const tabItems = $derived([
    { key: 'current', label: 'Current', count: running.length },
    { key: 'upcoming', label: 'Upcoming', count: queued.length },
    { key: 'finished', label: 'Finished', count: stats.succeeded },
    { key: 'failed', label: 'Failed', count: stats.failed },
    { key: 'cancelled', label: 'Cancelled', count: stats.cancelled },
  ] as const)
  const moves = [
    { direction: 'top', icon: ArrowUpToLine, up: true },
    { direction: 'up', icon: ArrowUp, up: true },
    { direction: 'down', icon: ArrowDown, up: false },
    { direction: 'bottom', icon: ArrowDownToLine, up: false },
  ]

  let currentPage = $state(1)
  let upcomingPage = $state(1)
  const currentLast = $derived(Math.max(1, Math.ceil(running.length / pageSize)))
  const upcomingLast = $derived(Math.max(1, Math.ceil(queued.length / pageSize)))
  $effect(() => { if (currentPage > currentLast) currentPage = currentLast })
  $effect(() => { if (upcomingPage > upcomingLast) upcomingPage = upcomingLast })
  const currentItems = $derived(running.slice((currentPage - 1) * pageSize, currentPage * pageSize))
  const upcomingItems = $derived(queued.slice((upcomingPage - 1) * pageSize, upcomingPage * pageSize))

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

<Header title="Overview" subtitle={today} />

<div class="stack gap-5 xl:gap-6">
  <section aria-label="System totals" class="panel grid grid-cols-2 overflow-hidden md:grid-cols-4">
    {#each metrics as metric}
      <a class="metric min-w-0 p-4 hover:bg-slate-50 sm:p-5 xl:px-6" href="#{metric.path}">
        <div class="row gap-2.5 text-[13px] font-medium text-slate-600">
          <span class="tile size-8 rounded-lg {metric.colors}"><metric.icon size={18} /></span>
          {metric.title}
        </div>
        <div class="mt-3 text-[30px] leading-tight font-[660] tracking-[-.04em] break-path sm:text-[33px]">{count(metric.value)}</div>
        <div class="hint mt-1 text-xs sm:text-[13px]">{metric.detail}</div>
      </a>
    {/each}
  </section>

  <div class="grid items-start gap-5 xl:grid-cols-[minmax(0,1.6fr)_minmax(320px,1fr)]">
    <section class="panel min-w-0">
      <div class="panel-head"><h2>Processing queue</h2></div>
      <nav class="row flex-wrap gap-1 border-b border-line px-3 py-2" aria-label="Queue views">
        {#each tabItems as item}
          <a href="#overview/{item.key}" aria-current={tab === item.key ? 'page' : undefined}
            class="row gap-2 rounded-lg px-3 py-2 text-[13px] font-semibold text-slate-600 hover:bg-slate-50 aria-[current=page]:bg-teal-50 aria-[current=page]:text-accent">
            {item.label}<span class="tag">{count(item.count)}</span>
          </a>
        {/each}
      </nav>

      {#if tab === 'current'}
        {#if currentItems.length}
          <div class="divide-y divide-line">
            {#each currentItems as job (job.id)}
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
        {:else}
          <Empty icon={ListVideo} title="Nothing running" text="Running jobs appear here with their worker and progress." />
        {/if}
        <Pager number={currentPage} total={running.length} onPage={page => currentPage = page} />
      {:else if tab === 'upcoming'}
        {#if !data.workers.some(w => w.online && !w.paused)}
          <p class="notice mx-4 mt-4 flex-wrap"><CircleAlert size={18} />No unpaused workers online. <a class="link" href="#workers">View workers</a></p>
        {/if}
        {#if upcomingItems.length}
          <ol class="divide-y divide-line">
            {#each upcomingItems as job, i (job.id)}
              {const index = $derived((upcomingPage - 1) * pageSize + i)}
              <li class="pad row flex-wrap gap-3">
                <span class="grid size-8 place-items-center rounded-lg bg-slate-100 text-xs font-semibold text-slate-600">{index + 1}</span>
                {@render details(job)}
                <div class="actions gap-3">
                  <div class="flex rounded-lg border border-line">
                    {#each moves as item}
                      {const label = $derived(`Move job ${job.id} ${item.direction === 'top' || item.direction === 'bottom' ? 'to ' : ''}${item.direction}`)}
                      <button class="icon-btn" aria-label={label} title={label} onclick={() => move(job, item.direction)}
                        disabled={app.pending.has('move') || (item.up ? index === 0 : index === queued.length - 1)}>
                        <item.icon />
                      </button>
                    {/each}
                  </div>
                  {@render cancel(job)}
                </div>
              </li>
            {/each}
          </ol>
        {:else}
          <Empty icon={ListVideo} title="Nothing queued" text="Queued jobs appear here in processing order." />
        {/if}
        <Pager number={upcomingPage} total={queued.length} onPage={page => upcomingPage = page} />
      {:else if tab === 'finished'}
        {#key tab}<JobHistory {data} statuses={['succeeded']} />{/key}
      {:else if tab === 'failed'}
        {#key tab}<JobHistory {data} statuses={['failed']} />{/key}
      {:else}
        {#key tab}<JobHistory {data} statuses={['cancelled']} />{/key}
      {/if}
    </section>

    <WorkerUsagePanel {data} />
  </div>
</div>

<style>
  .metric + .metric { border-left: 1px solid var(--color-line); }
  @media (max-width: 767px) {
    .metric:nth-child(odd) { border-left: 0; }
    .metric:nth-child(n+3) { border-top: 1px solid var(--color-line); }
  }
</style>
