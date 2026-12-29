<script lang="ts">
  import type { Snippet } from 'svelte'
  import { action, api, app, message } from './api.svelte'
  import { bytes, date } from './format'
  import type { ChangeBatch, ChangeItem } from './types'
  import { Page } from './page.svelte'
  import PageBar from './PageBar.svelte'
  import Badge from './Badge.svelte'

  let { revision, filters, batchId, select }: {
    revision: number; filters: string; batchId: number; select: Snippet<[number, number]>
  } = $props()
  const page = new Page<ChangeItem>(() => batchId ? '' : `/changes?${filters}`, () => String(revision))
  let batch = $state.raw<ChangeBatch>()
  let error = $state('')
  let retry = $state(0)
  $effect(() => {
    void revision
    void app.revision
    void retry
    if (!batchId) return
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)])
    api<ChangeBatch>(`/changes/${batchId}`, undefined, 'GET', signal).then(result => {
      if (!controller.signal.aborted) {
        batch = result
        error = ''
      }
    }).catch(reason => { if (!controller.signal.aborted) error = message(reason) })
    return () => controller.abort()
  })

  const items = $derived(batch?.items ?? page.items)
  function recheck(id: number) {
    return action(`recheck:${id}`, () => api(`/changes/${id}/recheck`, {}), 'Recheck requested.')
  }
</script>

<section class="panel">
  <div class="panel-head">
    {#if batchId}
      <div><h2>Batch #{batchId}</h2>
        {#if batch}<p class="hint mt-1 break-path">{batch.action} · {batch.actor} · {items.length} files</p>{/if}
      </div>
      {#if batch}<Badge status={batch.state} />{/if}
    {:else}<h2>Changes &amp; backups</h2>{/if}
  </div>
  {#if error}<p class="error m-4" role="alert">{error}<button class="btn small" onclick={() => retry++}>Retry</button></p>
  {:else if batchId && !batch}<p class="pad hint">Loading batch…</p>
  {:else if !items.length && !page.loading && !page.error}<p class="pad hint">No matching changes.</p>{/if}
  <div class="divide-y divide-line">
    {#each items as item (item.id)}
      <article class="pad break-path">
        <div class="row flex-wrap justify-between">
          <strong>{item.action} · {item.path}</strong><Badge status={item.phase} />
        </div>
        <p class="hint mt-1">
          {#if !batchId}<a class="link" href="#history/{item.batchId}">Batch #{item.batchId}</a> · {/if}
          Artifact #{item.artifactId} · Workflow #{item.workflowId} v{item.version}
          {#if item.analysisId} · <a class="link" href="#analysis/{item.analysisId}">Analysis #{item.analysisId}</a>{/if}
          · {date(item.created)}{item.finished ? ` – ${date(item.finished)}` : ''}
        </p>
        {#if item.backupState}<p class="hint">Backup status: {item.backupState}{item.backupState === 'installed' && item.backupExpires ? ` · Retain at least until ${date(item.backupExpires)}` : ''}</p>{/if}
        {#if item.error}<p class="error mt-2">{item.error}</p>{/if}
        <details class="hint mt-2">
          <summary>File evidence</summary>
          {#if item.relativeBackup}<p>Backup: {item.relativeBackup}</p>{/if}
          <p>{bytes(item.beforeBytes)} · <code>{item.oldHash}</code></p>
          <p>{bytes(item.afterBytes)} · <code>{item.newHash}</code></p>
          {#if item.removed?.length}<p>Removed indices: {item.removed.join(', ')}</p>{/if}
          {#each item.warnings ?? [] as warning}<p>{warning}</p>{/each}
        </details>
        {#if item.phase === 'attention'}
          <button class="btn small mt-2" disabled={app.pending.has(`recheck:${item.batchId}`)} onclick={() => recheck(item.batchId)}>Recheck batch #{item.batchId}</button>
        {:else if item.action === 'install' && item.phase === 'committed' && item.backupState === 'installed'}
          {@render select(item.fileId, item.artifactId)}
        {/if}
      </article>
    {/each}
  </div>
  {#if !batchId}<PageBar {page} />{/if}
</section>
