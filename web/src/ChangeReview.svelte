<script lang="ts">
  import { SvelteSet } from 'svelte/reactivity'
  import { action, api, app } from './api.svelte'
  import { bytes, count, date } from './format'
  import type { ChangeAction, Review } from './types'
  import Dialog from './Dialog.svelte'

  let { operation, review, staged, close, started }: {
    operation: ChangeAction; review: Review; staged: Map<number, string>; close: () => void; started: (id: number) => void
  } = $props()
  const descriptions = {
    install: 'Replace the media files and keep their originals as backups. Stop external writers before proceeding.',
    restore: 'Restore originals in reverse installation order. Displaced files will be kept.',
    purge: 'Permanently delete the original backups. You will no longer be able to restore these files.',
    retire: 'Permanently delete staged outputs only. Media files and reports will be kept.',
  }
  const labels = { install: 'Install', restore: 'Restore', retire: 'Delete staged outputs', purge: 'Delete backups' }
  const deleting = $derived(operation === 'retire' || operation === 'purge')
  const required = $derived(review.items.filter(item => item.warnings?.length || item.removed?.length))
  const acknowledged = new SvelteSet<number>()
  const size = $derived(review.items.length)
  const typeCount = $derived(size > 1 || deleting)
  const busy = $derived(app.pending.has('changes'))
  const blocked = $derived(review.items.some(item => item.blocked))
  const before = $derived(review.items.reduce((n, item) => n + item.beforeBytes, 0))
  const after = $derived(review.items.reduce((n, item) => n + item.afterBytes, 0))
  let typed = $state('')
  let error = $state('')
  let expired = $state(false)
  $effect(() => {
    const timer = window.setTimeout(() => expired = true, review.expires - Date.now())
    return () => clearTimeout(timer)
  })

  function submit() {
    return action('changes', async () => {
      const { id } = await api<{ id: number }>('/changes', {
        reviewId: review.reviewId, acknowledgedArtifactIds: [...acknowledged],
      })
      started(id)
    }, 'Batch submitted. Check each file for the outcome.', text => error = text)
  }
</script>

<Dialog title="Review: {labels[operation]}" {close} {busy}>
  <div class="stack">
    <p>{descriptions[operation]}</p>
    <p><strong>{size} selected</strong> · {#if deleting}Delete {bytes(operation === 'purge' ? after : before)}{:else}{bytes(before)} → {bytes(after)} (both retained){/if}</p>
    {#if size > 1}<p class="hint">The batch stops on the first failure. Earlier changes are not undone.</p>{/if}
    {#each review.items as item (item.artifactId)}
      <section class="break-path border-t border-line pt-3">
        <strong>{item.path}</strong>
        <p class="hint">Artifact #{item.artifactId} · Workflow #{item.workflowId} v{item.version}</p>
        {#if staged.has(item.artifactId)}<p class="hint">Staged: /staging/{staged.get(item.artifactId)}</p>{/if}
        {#if item.relativeBackup}<p class="hint">Backup: {item.relativeBackup}</p>{/if}
        <p class="hint">{operation === 'retire' ? 'Delete staged' : 'Current'}: {count(item.beforeBytes)} B</p>
        <p class="hint"><code>{item.oldHash}</code></p>
        {#if operation !== 'retire'}<p class="hint">{operation === 'purge' ? 'Delete backup' : 'Proposed'}: {count(item.afterBytes)} B</p>{/if}
        <p class="hint"><code>{item.newHash}</code></p>
        {#if item.removed?.length}<p class="text-rose-700">Removed stream indices: {item.removed.join(', ')}</p>{/if}
        {#each item.warnings ?? [] as warning}<p class="text-amber-800">{warning}</p>{/each}
        {#if item.blocked}<p class="error">Blocked: {item.blocked}</p>
        {:else if item.warnings?.length || item.removed?.length}
          <label class="row mt-2"><input type="checkbox" disabled={busy} checked={acknowledged.has(item.artifactId)}
            onchange={event => event.currentTarget.checked ? acknowledged.add(item.artifactId) : acknowledged.delete(item.artifactId)} />I accept these warnings and removals for #{item.artifactId}.</label>
        {/if}
      </section>
    {/each}
    {#if blocked}<p class="error">Remove blocked items and request another review.</p>
    {:else if expired}<p class="error">Review expired. Close and review again.</p>
    {:else}
      <p class="hint">Review expires {date(review.expires)}.</p>
      {#if typeCount}<label>Type {size} to confirm the count<input type="text" inputmode="numeric" autocomplete="off" bind:value={typed} disabled={busy} /></label>{/if}
    {/if}
    {#if error}<p role="alert" class="error">{error}</p>{/if}
    <div class="actions">
      <button class="btn" disabled={busy} onclick={close}>Cancel</button>
      <button class="btn danger" disabled={busy || expired || blocked || !!error || required.length !== acknowledged.size || (typeCount && typed !== String(size))} onclick={submit}>{labels[operation]} ({size})</button>
    </div>
  </div>
</Dialog>
