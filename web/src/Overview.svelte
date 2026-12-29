<script lang="ts">
  import {
    ArrowRight, Check, ChevronRight, CircleCheck, Clock3, File, Files, FolderPlus,
    ListVideo, Plus, Server, Workflow as WorkflowIcon,
  } from '@lucide/svelte'
  import type { Snapshot } from './types'
  import { basename, bytes, count, date } from './format'
  import Header from './Header.svelte'
  import Progress from './Progress.svelte'
  import Badge from './Badge.svelte'
  import stack from './stack.svg'

  let { data }: { data: Snapshot } = $props()
  let stats = $derived(data.stats)
  const registered = $derived(data.workers.filter(worker => worker.registered))
  let metrics = $derived([
    { title: 'Indexed files', value: stats.files, detail: `${bytes(stats.bytes)} in ${data.libraries.length} ${data.libraries.length === 1 ? 'library' : 'libraries'}`, icon: Files, colors: 'bg-teal-50 text-teal-700', path: 'libraries' },
    { title: 'Active jobs', value: stats.running + stats.queued, detail: `${count(stats.running)} running · ${count(stats.queued)} queued`, icon: ListVideo, colors: 'bg-blue-50 text-blue-600', path: 'queue' },
    { title: 'Workers online', value: stats.online, detail: `${registered.length} registered`, icon: Server, colors: 'bg-violet-50 text-violet-600', path: 'workers' },
    { title: 'Successful jobs', value: stats.succeeded, detail: `${count(stats.failed)} failed · ${count(stats.cancelled)} cancelled`, icon: CircleCheck, colors: 'bg-emerald-50 text-emerald-700', path: 'history' },
  ])
  let setup = $derived([
    { title: 'Add a library', detail: 'Index a folder under /media', icon: FolderPlus, done: !!data.libraries.length, path: data.libraries.length ? 'libraries' : 'libraries/new' },
    { title: 'Create a workflow', detail: 'Define how files are processed', icon: WorkflowIcon, done: !!data.workflows.length, path: data.workflows.length ? 'workflows' : 'workflows/new' },
    { title: 'Connect a worker', detail: 'Register a processing node', icon: Server, done: !!registered.length, path: 'workers' },
  ])
  const complete = $derived(setup.filter(task => task.done).length)
  const today = new Intl.DateTimeFormat(undefined, { dateStyle: 'full' }).format(new Date())
</script>

<Header title="Overview" subtitle={today}>
  {#if !data.libraries.length}<a class="btn primary" href="#libraries/new"><Plus />Add library</a>
  {:else if !data.workflows.length}<a class="btn primary" href="#workflows/new"><Plus />New workflow</a>
  {:else}<a class="btn primary" href="#libraries"><Plus />Queue files</a>{/if}
</Header>

<div class="stack gap-5 xl:gap-6">
  <section aria-label="System totals" class="panel grid grid-cols-2 overflow-hidden md:grid-cols-4">
    {#each metrics as metric, i}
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

  <div class="grid min-w-0 gap-5 md:grid-cols-[minmax(0,1.65fr)_minmax(300px,1fr)] xl:gap-6">
    <section class="panel flex flex-col">
      <div class="panel-head">
        <h2>Processing queue</h2>
        <a class="link" href="#queue">View queue <ArrowRight size={15} /></a>
      </div>
      {#if !data.jobs.length}
        <div class="flex grow flex-col items-center justify-center px-6 py-8 text-center">
          <img src={stack} alt="" class="mb-3 w-48" />
          <h3 class="text-[15px]">Your queue is empty</h3>
          <p class="hint mt-1.5 max-w-76">Select files in a library and choose a workflow to start processing.</p>
        </div>
      {:else}
        <div class="divide-y divide-line">
          {#each data.jobs.slice(0, 4) as job (job.id)}
            <a href="#queue" class="row justify-between gap-4 px-5 py-4 hover:bg-slate-50">
              <div class="min-w-0"><p class="truncate font-medium" title={job.path}>{basename(job.path)}</p>
                <p class="hint truncate">{job.workflowName} · v{job.version}</p>
              </div>
              <div class="w-1/3 shrink-0 text-right"><Progress {job} /></div>
            </a>
          {/each}
        </div>
      {/if}
    </section>

    {#if complete < setup.length}
      <section class="panel">
        <div class="panel-head"><h2>Getting started</h2><span class="tag rounded-full bg-teal-50 text-accent">{complete} of {setup.length}</span></div>
        <div class="divide-y divide-line px-4 sm:px-5">
          {#each setup as task}
            <a href="#{task.path}" class="row group gap-3 py-5">
              <span class="tile size-9 rounded-[10px] {task.done ? 'bg-teal-50' : 'bg-slate-100 text-slate-600 group-hover:bg-teal-50 group-hover:text-accent'}">
                {#if task.done}<Check size={19} aria-label="Completed" />{:else}<task.icon size={18} />{/if}
              </span>
              <div class="grow">
                <p class={['text-[13.5px] font-semibold group-hover:text-accent', task.done && 'line-through']}>{task.title}</p>
                <p class="hint mt-0.5 text-xs">{task.detail}</p>
              </div>
              <ChevronRight size={16} class="text-slate-400 group-hover:text-accent" />
            </a>
          {/each}
        </div>
      </section>
    {:else}
      <section class="panel">
        <div class="panel-head"><h2>Workers</h2><a class="link" href="#workers">View workers <ArrowRight size={15} /></a></div>
        <div class="divide-y divide-line px-5">
          {#each registered.slice(0, 4) as worker (worker.id)}
            <div class="row py-4">
              <Server size={18} class="text-muted" />
              <div class="min-w-0 grow"><p class="truncate font-semibold">{worker.name}</p>
                <p class="hint truncate">{worker.hardware || worker.id}</p>
              </div>
              <Badge status={!worker.online ? 'offline' : worker.paused ? 'paused' : 'online'} />
            </div>
          {/each}
        </div>
      </section>
    {/if}
  </div>

  <section class="panel overflow-hidden">
    <div class="panel-head"><h2>Recent activity</h2><a class="link" href="#history">View history <ArrowRight size={15} /></a></div>
    {#if data.recent.length}
      <table class="table-fixed">
        <thead><tr><th>File</th><th class="hidden w-1/4 sm:table-cell">Workflow</th><th class="w-32">Status</th><th class="hidden w-56 text-right md:table-cell">Finished</th></tr></thead>
        <tbody>
          {#each data.recent as job (job.id)}
            <tr>
              <td title={job.path}><div class="row"><File size={16} class="text-muted" /><span class="truncate font-medium">{basename(job.path)}</span></div>
                <p class="hint truncate sm:hidden">{job.workflowName}</p></td>
              <td class="hidden truncate sm:table-cell">{job.workflowName} <span class="hint">v{job.version}</span></td>
              <td><Badge status={job.status} /></td>
              <td class="hidden text-right text-muted md:table-cell">{date(job.finished)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    {:else}
      <div class="row gap-4 px-5 py-7 sm:px-6">
        <span class="tile rounded-full bg-slate-100 text-muted"><Clock3 size={19} /></span>
        <div><h3>No activity yet</h3><p class="hint mt-1">Completed, failed and cancelled jobs will appear here.</p></div>
      </div>
    {/if}
  </section>
</div>

<style>
  .metric + .metric { border-left: 1px solid var(--color-line); }
  @media (max-width: 767px) {
    .metric:nth-child(odd) { border-left: 0; }
    .metric:nth-child(n+3) { border-top: 1px solid var(--color-line); }
  }
</style>
