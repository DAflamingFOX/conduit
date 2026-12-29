<script lang="ts">
  import { SvelteSet } from 'svelte/reactivity'
  import { ChevronDown, ChevronRight, CircleCheck, FileOutput, History, Replace, RotateCcw, SearchX } from '@lucide/svelte'
  import { app, retryJob } from './api.svelte'
  import { bytes, count, date, workerName } from './format'
  import type { Artifact, Job, Snapshot } from './types'
  import { Page } from './page.svelte'
  import PageBar from './PageBar.svelte'
  import Search from './Search.svelte'
  import Header from './Header.svelte'
  import Empty from './Empty.svelte'
  import Badge from './Badge.svelte'

  let { data }: { data: Snapshot } = $props()
  const expanded = new SvelteSet<number>()
  const page = new Page<Job>(
    () => '/history',
    () => `${data.stats.succeeded}:${data.stats.failed}:${data.stats.cancelled}:` +
      data.recent.map(job => `${job.id}:${job.finished}:${job.artifacts.some(a => a.replaced)}`).join(';'),
  )

  function replace(job: Job, artifact: Artifact) {
    app.confirm = {
      title: 'Replace original file?', validateOutput: true,
      description: `Replace “${job.path}” with “/staging/${artifact.path}” (${bytes(artifact.size)})? This changes the source file on disk. Conduit will validate the result and back up the original before replacing it.`,
      path: `/artifacts/${artifact.id}/replace`, label: 'Replace original', success: 'Original file backed up and replaced.',
    }
  }
</script>

<Header title="History" subtitle="{count(data.stats.succeeded)} successful · {count(data.stats.failed)} failed · {count(data.stats.cancelled)} cancelled" />
<section class="panel">
  <div class="panel-head">
    <div><h2>Job history</h2><p class="hint mt-1">{bytes(data.stats.outputBytes)} of output</p></div>
    <Search {page} label="Search job paths" />
  </div>
  {#if page.items.length}
    <div class="divide-y divide-line">
      {#each page.items as job (job.id)}
        {const open = $derived(expanded.has(job.id))}
        <article>
          <button class="flex w-full items-start gap-2 px-4 py-4 text-left hover:bg-slate-50 sm:items-center sm:gap-4 sm:px-5" aria-expanded={open} onclick={() => open ? expanded.delete(job.id) : expanded.add(job.id)}>
            {#if open}<ChevronDown size={17} class="mt-0.5 text-muted" />{:else}<ChevronRight size={17} class="mt-0.5 text-muted" />{/if}
            <span class="min-w-0 grow break-path">
              <strong>{job.path}</strong>
              <span class="hint mt-1 block">#{job.id} · {job.workflowName} v{job.version}</span>
              <span class="hint block sm:hidden">{date(job.finished)}</span>
            </span>
            <Badge status={job.status} />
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
              <section>
                <h3 class="mb-2">Attempts <span class="tag">{job.attempts.length}</span></h3>
                {#if job.attempts.length}
                  <ol class="divide-y divide-line rounded-xl border border-line bg-white">
                    {#each job.attempts as attempt (attempt.id)}
                      <li class="p-4">
                        <div class="row flex-wrap justify-between">
                          <div class="break-path"><strong>#{attempt.id} · {workerName(data.workers, attempt.workerId)}</strong>
                            <p class="hint mt-1">{date(attempt.started)} – {attempt.finished ? date(attempt.finished) : 'In progress'}</p>
                          </div>
                          <Badge status={attempt.status} />
                        </div>
                        {#if attempt.error}<p class="mt-2 text-[13px] break-path whitespace-pre-wrap text-rose-700">{attempt.error}</p>{/if}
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
                      <li class="row flex-wrap justify-between gap-3 p-4">
                        <div class="row min-w-0 flex-[1_1_220px]">
                          <FileOutput size={18} class="text-accent" />
                          <div class="min-w-0 break-path"><code>/staging/{artifact.path}</code>
                            <p class="hint">{artifact.step} · {bytes(artifact.size)}</p>
                          </div>
                        </div>
                        {#if artifact.replaced}<span class="tag bg-teal-50 text-accent"><CircleCheck size={15} />Original replaced</span>
                        {:else if !artifact.replaceable}<span class="hint">Staged output only</span>
                        {:else if !data.settings.replacementEnabled}<a href="#settings" class="link">Replacement disabled</a>
                        {:else}
                          <button class="btn small danger" onclick={() => replace(job, artifact)}><Replace />Replace original</button>
                        {/if}
                      </li>
                    {/each}
                  </ul>
                {:else}<p class="hint">No published outputs.</p>{/if}
              </section>
            </div>
          {/if}
        </article>
      {/each}
    </div>
  {:else if !page.loading && !page.error}
    {#if page.query}<Empty icon={SearchX} title="No matching jobs" text="Try a different filename or path." />
    {:else}<Empty icon={History} title="No finished jobs" text="When a job finishes, open it here to inspect attempts, errors and published artifacts."><a class="link" href="#queue">View queue</a></Empty>{/if}
  {/if}
  <PageBar {page} />
</section>
