<script lang="ts">
  import { CircleCheck, SearchX } from '@lucide/svelte'
  import type { Replacement, Snapshot } from './types'
  import { bytes, count, date, savings } from './format'
  import { Page } from './page.svelte'
  import Header from './Header.svelte'
  import Empty from './Empty.svelte'
  import Search from './Search.svelte'
  import PageBar from './PageBar.svelte'
  import Compare from './Compare.svelte'

  let { data, section }: { data: Snapshot; section?: string } = $props()
  const id = $derived(section && /^[1-9]\d*$/.test(section) ? Number(section) : 0)
  const revision = $derived([
    data.pendingReplacements, data.stats.succeeded, data.changeRevision, data.safetyRevision,
    data.settings.replacementEnabled,
    ...data.jobs.map(job => `${job.id}:${job.fileId}`),
    ...data.libraries.map(lib => `${lib.id}:${lib.lastScan}:${lib.scanning}`),
  ].join(':'))
  const page = new Page<Replacement>(() => id ? '' : '/replacements', () => revision)
</script>

{#if id}
  {#key id}<Compare {id} {revision} enabled={data.settings.replacementEnabled} />{/key}
{:else}
  <Header title="Review" subtitle="{count(data.pendingReplacements)} pending · Compare one staged result at a time. Nothing changes until you confirm." />
  {#if !data.settings.replacementEnabled}
    <p class="notice mb-4">Replacement is disabled. You can still compare and download both files.</p>
  {/if}
  <section class="panel">
    <div class="panel-head"><h2>Pending replacements</h2><Search {page} label="Search original paths" /></div>
    {#if page.items.length}
      <ul class="divide-y divide-line">
        {#each page.items as item (item.artifactId)}
          <li class="pad flex flex-wrap items-center justify-between gap-4">
            <div class="min-w-0 flex-[1_1_300px] break-path">
              <strong>{item.path}</strong>
              <p class="hint mt-1">{item.workflow} v{item.version} · Job #{item.jobId} · Finished {date(item.finished)}</p>
              {#if item.blocked}<p class="mt-1 text-xs text-amber-800">Blocked: {item.blocked}</p>{/if}
            </div>
            <div>{bytes(item.beforeBytes)} → <strong>{bytes(item.afterBytes)}</strong>
              <p class="hint">File savings: {savings(item.beforeBytes - item.afterBytes)}</p>
            </div>
            <a class="btn" href="#review/{item.artifactId}">Compare</a>
          </li>
        {/each}
      </ul>
    {:else if !page.loading && !page.error}
      {#if page.query}<Empty icon={SearchX} title="No matches" text="Try a different original path." />
      {:else}<Empty icon={CircleCheck} title="No pending replacements" text="Eligible full-length outputs appear here after server validation." />{/if}
    {/if}
    <PageBar {page} />
  </section>
{/if}
