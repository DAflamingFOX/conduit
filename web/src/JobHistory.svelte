<script lang="ts">
  import { onDestroy } from 'svelte'
  import { SvelteMap, SvelteSet } from 'svelte/reactivity'
  import { ChevronDown, ChevronRight, FileOutput, History, RotateCcw, SearchX } from '@lucide/svelte'
  import { action, api, app, retryJob } from './api.svelte'
  import ChangeReview from './ChangeReview.svelte'
  import { bytes, count, date, elapsed, savings, workerName } from './format'
  import JobReport from './JobReport.svelte'
  import Findings from './Findings.svelte'
  import type { Job, Review, Snapshot } from './types'
  import { Page } from './page.svelte'
  import PageBar from './PageBar.svelte'
  import Search from './Search.svelte'
  import Empty from './Empty.svelte'
  import Badge from './Badge.svelte'

  let { data, statuses }: { data: Snapshot; statuses: ('succeeded' | 'failed' | 'cancelled')[] } = $props()
  const query = $derived(statuses.map(status => `status=${encodeURIComponent(status)}`).join('&'))
  const page = new Page<Job>(
    () => `/history?${query}`,
    () => `${data.stats.succeeded}:${data.stats.failed}:${data.stats.cancelled}:${data.changeRevision}`,
  )
  const expanded = new SvelteSet<number>()
  const selected = new SvelteMap<number, { id: number; path?: string }>()
  const allowsRetirement = $derived(statuses.includes('succeeded'))
  const busy = $derived(app.pending.has('preview'))
  const controller = new AbortController()
  let preview = $state.raw<{ review: Review; operation: 'retire'; staged: Map<number, string> }>()
  onDestroy(() => controller.abort())

  function reviewRetirement() {
    const values = [...selected.values()]
    const artifactIds = values.map(item => item.id)
    const staged = new Map(values.flatMap(item => item.path ? [[item.id, item.path] as const] : []))
    return action('preview', async () => {
      try {
        const review = await api<Review>('/changes/preview', { action: 'retire', artifactIds }, 'POST', controller.signal)
        if (controller.signal.aborted) return
        preview = { operation: 'retire', review, staged }
      } catch (reason) {
        if (controller.signal.aborted) return
        throw reason
      }
    }, '')
  }

  function started(id: number) {
    preview = undefined
    selected.clear()
    location.hash = `changes/${id}`
  }
</script>

{#snippet select(fileId: number, id: number, path?: string)}
  {const checked = $derived(selected.get(fileId)?.id === id)}
  <label class="row mt-2"><input type="checkbox" {checked}
    disabled={busy || (!checked && (selected.size >= 100 || selected.has(fileId)))}
    onchange={event => event.currentTarget.checked ? selected.set(fileId, { id, path }) : selected.delete(fileId)} />
    Select #{id} for retirement
  </label>
{/snippet}

<div class="panel-head">
  <p class="hint">{bytes(data.stats.outputBytes)} of output</p>
  <Search {page} label="Search job paths" />
</div>

{#if selected.size}
  <div class="panel pad sticky top-2 z-10 mb-4 flex flex-wrap items-center gap-3">
    <strong>{selected.size} of 100 selected across pages</strong>
    <button class="btn small" disabled={busy} onclick={() => selected.clear()}>Clear</button>
    <button class="btn small danger" disabled={busy} onclick={reviewRetirement}>Review retirement</button>
  </div>
{/if}
{#if preview}
  <ChangeReview {...preview} close={() => preview = undefined} {started} />
{/if}

{#if page.items.length}
  <div class="divide-y divide-line">
    {#each page.items as job (job.id)}
      {const open = $derived(expanded.has(job.id))}
      <article>
        <button class="flex w-full items-start gap-2 px-4 py-4 text-left hover:bg-slate-50 sm:items-center sm:gap-4 sm:px-5" aria-expanded={open} onclick={() => open ? expanded.delete(job.id) : expanded.add(job.id)}>
          {#if open}<ChevronDown size={17} class="mt-0.5 text-muted" />{:else}<ChevronRight size={17} class="mt-0.5 text-muted" />{/if}
          <span class="min-w-0 grow break-path">
            <strong>{job.path}</strong>
            <span class="hint mt-1 block">Job #{job.id} · {job.workflowName} (#{job.workflowId}) v{job.version}</span>
            <span class="hint block sm:hidden">{date(job.finished)}</span>
          </span>
          <span class="hint hidden w-48 shrink-0 text-right sm:block">{date(job.finished)}</span>
        </button>
        {#if open}
          <div class="stack pad border-t border-line bg-slate-50">
            <div class="flex flex-wrap items-center justify-between gap-3">
              <p class="hint">Created {date(job.created)} · Finished {date(job.finished)}</p>
              {#if job.status === 'cancelled' || job.status === 'failed'}
                <button class="btn small" disabled={app.pending.has(`job:${job.id}`)} onclick={() => retryJob(job.id)}><RotateCcw />Retry job</button>
              {/if}
            </div>
            {#if job.step}<p class="hint break-path">Last step: {job.step}</p>{/if}
            {#if job.error}<p class="error">{job.error}</p>{/if}
            <JobReport {job}>
            {#snippet children(report)}
            <section>
              <h3 class="mb-2">Attempts <span class="tag">{job.attempts.length}</span></h3>
              {#if job.attempts.length}
                <ol class="divide-y divide-line rounded-xl border border-line bg-white">
                  {#each job.attempts as attempt (attempt.id)}
                    {const evidence = $derived(report?.attempts.find(item => item.id === attempt.id))}
                    <li class="p-4">
                      <div class="row flex-wrap justify-between">
                        <div class="break-path"><strong>#{attempt.id} · {workerName(data.workers, attempt.workerId)}</strong>
                          <p class="hint mt-1">{date(attempt.started)} – {attempt.finished ? date(attempt.finished) : 'In progress'}</p>
                        </div>
                        <Badge status={attempt.status} />
                      </div>
                      {#if attempt.error}<p class="mt-2 text-[13px] break-path whitespace-pre-wrap text-rose-700">{attempt.error}</p>{/if}
                      <p class="hint mt-1">
                        Elapsed: {elapsed(attempt.finished ? attempt.finished - attempt.started : undefined)}
                        · Sampled worker memory peak: {evidence?.peakMemoryBytes == null ? 'unknown' : bytes(evidence.peakMemoryBytes)}
                        {#if evidence?.failureKind} · Failure: {evidence.failureKind}{/if}
                        {#if evidence?.rejectionState} · Quarantine: {evidence.rejectionState}{/if}
                      </p>
                      {#if evidence?.available}
                        <Findings title="Worker telemetry" items={evidence.worker} />
                        <Findings title="Server validation" items={evidence.server} />
                      {:else if report}
                        <p class="hint mt-2">Evidence unavailable for this attempt.</p>
                      {/if}
                    </li>
                  {/each}
                </ol>
              {:else}<p class="hint">No worker started this job.</p>{/if}
            </section>
            <section>
              <h3 class="mb-2">Artifacts <span class="tag">{job.artifacts.length}</span></h3>
              {#if job.artifacts.length}
                <ul class="divide-y divide-line rounded-xl border border-line bg-white">
                  {#each job.artifacts as artifact (artifact.id)}
                    {const check = $derived(report?.artifacts.find(item => item.id === artifact.id))}
                    <li class="row flex-wrap justify-between gap-3 p-4">
                      <div class="row min-w-0 flex-[1_1_220px]">
                        <FileOutput size={18} class="text-accent" />
                        <div class="min-w-0 break-path"><code>/staging/{artifact.path}</code>
                          <p class="hint">{artifact.step} · {bytes(artifact.size)}</p>
                        </div>
                      </div>
                      {#if artifact.retired}<span class="tag">Staged output retired</span>
                      {:else if artifact.backupState || artifact.replaced}
                        <a class="link" href="#changes">Changes &amp; backups · {artifact.backupState || 'legacy'}</a>
                      {:else}
                        {#if !artifact.replaceable}<span class="hint">Staging only · no eligible full-file replacement</span>
                        {:else if check?.decision === 'verified' || check?.decision === 'review'}
                          <a class="btn small" href="#review/{artifact.id}">Compare replacement</a>
                        {/if}
                        {#if allowsRetirement && check?.decision === 'verified'}
                          {@render select(job.fileId, artifact.id, artifact.path)}
                        {/if}
                      {/if}
                      {#if report}
                        <div class="w-full min-w-0 border-t border-line pt-3">
                          <div class="row flex-wrap">
                            <strong>Verification</strong><Badge status={check?.decision || 'unavailable'} />
                            <span class="hint">Backup: {artifact.backupState || (artifact.replaced ? 'legacy' : 'not installed')}
                              {#if artifact.backupState === 'installed' && artifact.backupExpires} · Retain at least until {date(artifact.backupExpires)}{/if}
                            </span>
                          </div>
                          <p class="hint mt-2">
                            Source: {report.inputBytes == null ? 'unknown' : `${bytes(report.inputBytes)} (${count(report.inputBytes)} B)`}
                            → Output: {bytes(artifact.size)} ({count(artifact.size)} B)
                            · File savings: {report.inputBytes == null ? 'unknown' : savings(report.inputBytes - artifact.size)}
                          </p>
                          {#if check?.sourceSHA256 || check?.outputSHA256}
                            <details class="hint mt-2">
                              <summary>SHA-256 digests</summary>
                              <p>Source: <code>{check.sourceSHA256 || 'unavailable'}</code></p>
                              <p>Output: <code>{check.outputSHA256 || 'unavailable'}</code></p>
                            </details>
                          {/if}
                          {#if check?.report?.length}
                            <Findings title="Output checks" items={check.report} />
                          {/if}
                        </div>
                      {/if}
                    </li>
                  {/each}
                </ul>
              {:else}<p class="hint">No published outputs.</p>{/if}
            </section>
            {/snippet}
            </JobReport>
          </div>
        {/if}
      </article>
    {/each}
  </div>
{:else if !page.loading && !page.error}
  {#if page.query}<Empty icon={SearchX} title="No matching jobs" text="Try a different filename or path." />
  {:else if allowsRetirement}<Empty icon={History} title="No finished jobs" text="When a job finishes, open it here to inspect attempts, errors and published artifacts."><a class="link" href="#overview/current">View queue</a></Empty>
  {:else if statuses.includes('cancelled')}<Empty icon={History} title="No cancelled jobs" text="Cancelled jobs appear here with retry controls."><a class="link" href="#overview/current">View queue</a></Empty>
  {:else}<Empty icon={History} title="No failed jobs" text="Failed jobs appear here with errors and retry controls."><a class="link" href="#overview/current">View queue</a></Empty>{/if}
{/if}
<PageBar {page} />
