<script lang="ts">
  import { untrack } from 'svelte'
  import { SvelteMap } from 'svelte/reactivity'
  import { action, api, app, message } from './api.svelte'
  import { bytes, count, date, elapsed, savings } from './format'
  import { Page } from './page.svelte'
  import type { AnalysisItem, AnalysisSummary, Snapshot } from './types'
  import Header from './Header.svelte'
  import Badge from './Badge.svelte'
  import PageBar from './PageBar.svelte'
  import Search from './Search.svelte'
  import Dialog from './Dialog.svelte'
  import AnalysisReview from './AnalysisReview.svelte'

  let { data, section = '' }: { data: Snapshot; section?: string } = $props()
  // App keys this view by the hash section, including library/workflow shortcuts.
  const route = untrack(() => section)
  const id = Number(route) || 0
  const endpoint = `/analyses/${id}`
  const initialWorkflow = untrack(() => data.workflows.find(w => route === `workflow-${w.id}`))
  let libraryId = $state(initialWorkflow?.libraryId || untrack(() => data.libraries.find(l => route === `library-${l.id}`)?.id ?? data.libraries[0]?.id ?? 0))
  let workflowId = $state(initialWorkflow?.id ?? 0)
  const library = $derived(data.libraries.find(l => l.id === libraryId))
  const workflows = $derived(data.workflows.filter(w => !w.libraryId || w.libraryId === libraryId))
  const workflow = $derived(workflows.find(w => w.id === workflowId))
  const ready = $derived(library?.lastScan && !library.scanning && !library.error)
  const categories = ['skipped', 'compliant', 'encode', 'tracks', 'remux', 'sample', 'other', 'blocked']
  const flags = ['protected', 'needsReview', 'provisional', 'duplicate', 'excluded', 'reviewed', 'queued']
  const label = (key: string) => key === 'needsReview' ? 'Needs review' : key[0].toUpperCase() + key.slice(1)
  let category = $state('')
  let flag = $state('')
  let report = $state.raw<AnalysisSummary>()
  let error = $state('')
  let fileId = $state(0)
  let confirming = $state(false)
  let queueError = $state('')
  const selected = new SvelteMap<number, string>()
  const busy = $derived(app.pending.has('analysis'))
  const editable = $derived(!error && !!report?.current && report.status === 'completed')
  const revision = $derived(`${data.analysisRevision}:${data.libraries.map(l => `${l.id}:${l.lastScan}:${l.scanning}`)}:${data.workflows.map(w => `${w.id}:${w.version}`)}`)
  const successes = $derived(data.stats.succeeded)
  const runs = new Page<AnalysisSummary>(() => id ? '' : '/analyses', () => revision)
  const files = new Page<AnalysisItem>(() => id ? `${endpoint}/items?category=${category}&flag=${flag}` : '', () => revision)
  const hidden = $derived(selected.size - files.items.filter(item => selected.has(item.fileId)).length)

  $effect(() => {
    if (!id) return
    void revision
    void successes
    void app.revision
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)])
    api<AnalysisSummary>(endpoint, undefined, 'GET', signal).then(result => {
      if (controller.signal.aborted) return
      report = result
      error = ''
      if (!result.current) selected.clear()
    }).catch(reason => { if (!controller.signal.aborted) error = message(reason) })
    return () => controller.abort()
  })

  function describe(run: AnalysisSummary) {
    const name = data.libraries.find(l => l.id === run.libraryId)?.name ?? `Library #${run.libraryId}`
    const flow = data.workflows.find(w => w.id === run.workflowId)?.name ?? `Workflow #${run.workflowId}`
    return `${name} · ${flow} v${run.version}`
  }

  async function start() {
    if (!workflow) return
    const input = { libraryId, workflowId, version: workflow.version }
    const origin = location.hash
    await action('analysis', async () => {
      const run = await api<{ id: number }>('/analyses', input)
      if (location.hash === origin) location.hash = `analysis/${run.id}`
    }, '')
  }

  function selectable(item: AnalysisItem) {
    return editable && item.category && !['blocked', 'skipped', 'compliant'].includes(item.category)
      && !item.jobId && !item.excluded && !item.details.duplicate
      && (item.reviewed || !(item.details.needsReview || item.details.protected || item.details.provisional))
  }

  async function queue() {
    const fileIds = Array.from(selected.keys())
    queueError = ''
    if (await action('analysis', () => api(`${endpoint}/queue`, { fileIds }, 'POST', null),
      `Queued ${fileIds.length} for staging.`, text => queueError = text)) {
      selected.clear()
      confirming = false
    }
    app.revision++
  }
</script>

{#if !id}
  <Header title="Analysis" subtitle="Preview an indexed library without scanning it, creating jobs or writing media." />
  <div class="stack">
    <section class="panel pad stack">
      <h2>New analysis</h2>
      <div class="grid gap-4 sm:grid-cols-2">
        <label>Library<select bind:value={libraryId} disabled={busy} onchange={() => workflowId = 0}>
          {#each data.libraries as l}<option value={l.id}>{l.name}</option>{/each}
        </select></label>
        <label>Saved workflow<select bind:value={workflowId} disabled={busy}>
          <option value={0}>Choose a workflow</option>
          {#each workflows as w}<option value={w.id}>{w.name} · v{w.version}</option>{/each}
        </select></label>
      </div>
      <div class="row flex-wrap justify-between">
        <div class="hint">
          {#if library?.lastScan}<p>{count(library.fileCount)} files · Indexed {date(library.lastScan)}</p>{/if}
          {#if !ready}A completed, error-free scan is required. <a class="link" href="#libraries">View libraries</a>{/if}
          {#if !workflows.length}<a class="link" href="#workflows">Choose or create a compatible workflow</a>{/if}
        </div>
        <button class="btn primary" disabled={!ready || !workflow || busy} onclick={start}>Start analysis</button>
      </div>
    </section>
    <section class="panel">
      <div class="panel-head"><h2>Saved analyses</h2></div>
      <div class="divide-y divide-line">
        {#each runs.items as run (run.id)}
          <a href="#analysis/{run.id}" class="row flex-wrap justify-between p-4 hover:bg-slate-50">
            <div class="min-w-0 break-path"><strong>#{run.id} · {describe(run)}</strong>
              <p class="hint">{date(run.created)} · {count(run.processed)} / {count(run.total)} files{run.current ? '' : ' · Outdated'}</p>
            </div><Badge status={run.status} />
          </a>
        {/each}
        {#if !runs.loading && !runs.total && !runs.error}<p class="hint pad">No saved analyses yet.</p>{/if}
      </div>
      <PageBar page={runs} />
    </section>
  </div>
{:else}
  <Header title="Analysis #{id}" subtitle={report ? describe(report) : 'Loading report…'}>
    <a class="btn" href="#analysis">All analyses</a>
  </Header>
  {#if error}<div class="error mb-4" role="alert">{error}<button class="btn small" onclick={() => app.revision++}>Retry</button></div>{/if}
  {#if report}
    <div class="stack">
      <section class="panel pad stack">
        <div class="row flex-wrap">
          <Badge status={report.status} /><strong>{count(report.processed)} / {count(report.total)} files · {bytes(report.bytes)}</strong>
          <span class="hint">Started {date(report.created)} · Scan #{report.generation}</span>
          {#if report.status === 'running'}
            <button class="btn small danger ml-auto" disabled={busy} onclick={() => action('analysis', () => api(`${endpoint}/cancel`, {}), 'Analysis cancelled.')}>Cancel analysis</button>
          {/if}
        </div>
        {#if report.error}<p class="error">{report.error}</p>{/if}
        {#if !report.current}<p class="notice">Read-only: the library or workflow changed. Start a new analysis to queue files.</p>
        {:else if !editable}<p class="hint">Only a completed analysis can be edited or queued.</p>{/if}
        {#each [categories, flags] as group}
          <div class="row flex-wrap">
            {#each group as key}
              <button class={['btn small', { primary: category === key || flag === key }]} onclick={() => {
                if (group === categories) category = category === key ? '' : key
                else flag = flag === key ? '' : key
                files.number = 1
              }}>{label(key)} <strong>{count(report.totals?.[key] ?? 0)}</strong></button>
            {/each}
          </div>
        {/each}
        <div>
          <h3>Estimates for {count(report.estimate.covered)} of {count(report.total)} files</h3>
          <p class="mt-1">Single-worker time: {elapsed(report.estimate.elapsedMs)} · File savings: {savings(report.estimate.savingsBytes)}</p>
          <p class="hint">Estimates cover pending encodes, track changes and remuxes with at least three comparable full-file results for this workflow version. Duplicates, queued and excluded files do not count. Savings are not a staging space budget.</p>
        </div>
      </section>
      <section class="panel">
        <div class="panel-head">
          <h2>Files · {count(files.total)}</h2>
          <div class="flex w-full flex-wrap gap-2 md:w-auto md:flex-nowrap">
            <select aria-label="Category" bind:value={category} onchange={() => files.number = 1}><option value="">All categories</option>{#each categories as key}<option value={key}>{label(key)}</option>{/each}</select>
            <select aria-label="Flag" bind:value={flag} onchange={() => files.number = 1}><option value="">All flags</option>{#each flags as key}<option value={key}>{label(key)}</option>{/each}</select>
            <Search page={files} label="Search paths" />
          </div>
        </div>
        {#if selected.size}
          <div class="row sticky top-16 z-10 flex-wrap bg-teal-50 p-4 lg:top-0">
            <strong class="mr-auto">{selected.size} / 100 selected · {hidden} off page</strong>
            <button class="link" disabled={busy} onclick={() => selected.clear()}>Clear</button>
            <button class="btn primary" disabled={!editable || busy} onclick={() => { queueError = ''; confirming = true }}>Queue selected</button>
          </div>
        {/if}
        <div class="divide-y divide-line">
          {#each files.items as item (item.fileId)}
            <div class="row flex-wrap p-4">
              <input type="checkbox" aria-label="Select {item.path}" checked={selected.has(item.fileId)} disabled={busy || (!selected.has(item.fileId) && (!selectable(item) || selected.size >= 100))}
                onchange={event => event.currentTarget.checked ? selected.set(item.fileId, item.path) : selected.delete(item.fileId)} />
              <div class="min-w-0 flex-[1_1_180px] break-path"><strong>{item.path}</strong>
                <div class="row mt-1 flex-wrap gap-1.5">
                  <span class="hint">{bytes(item.size)}</span><Badge status={item.category || 'pending'} />
                  {#if item.details.protected}<span class="tag">Protected</span>{/if}
                  {#if item.details.provisional}<span class="tag">Provisional</span>{/if}
                  {#if item.details.duplicate}<span class="tag">Duplicate</span>{/if}
                  {#if item.excluded}<span class="tag">Excluded</span>{/if}
                  {#if item.reviewed}<span class="tag">Reviewed</span>{:else if item.details.needsReview || item.details.protected || item.details.provisional}<span class="tag bg-amber-50 text-amber-800">Needs review</span>{/if}
                  {#if item.jobId}<a class="link" href={data.jobs.some(job => job.id === item.jobId) ? '#queue' : '#history'}>Job #{item.jobId}</a>{/if}
                </div>
                {#if item.details.cacheBudgetBytes != null && item.details.stageBudgetBytes != null}
                  <p class="hint mt-1">Budget: {bytes(item.details.cacheBudgetBytes)} cache · {bytes(item.details.stageBudgetBytes)} staging</p>
                {/if}
              </div>
              <button class="btn small" disabled={!item.category} onclick={() => fileId = item.fileId}>Details</button>
            </div>
          {/each}
          {#if !files.loading && !files.total && !files.error}<p class="hint pad">No files match this view.</p>{/if}
        </div>
        <PageBar page={files} />
      </section>
    </div>
    {#if fileId}
      <AnalysisReview path="{endpoint}/items/{fileId}" {editable} close={() => fileId = 0} saved={() => { selected.delete(fileId); app.revision++ }} />
    {/if}
    {#if confirming}
      <Dialog title="Queue {selected.size} for staging?" {busy} close={() => confirming = false}>
        <div class="stack">
          <p class="break-path">{describe(report)}. This does not authorize replacement.</p>
          <ol class="max-h-60 list-decimal overflow-auto pl-6 text-sm">{#each Array.from(selected.values()) as path}<li class="break-path">{path}</li>{/each}</ol>
          {#if queueError}<p class="error" role="alert">{queueError}</p>{/if}
          <div class="actions"><button class="btn" disabled={busy} onclick={() => confirming = false}>Cancel</button>
            <button class="btn primary" disabled={busy || !editable || !selected.size} onclick={queue}>Confirm queue</button></div>
        </div>
      </Dialog>
    {/if}
  {/if}
{/if}
