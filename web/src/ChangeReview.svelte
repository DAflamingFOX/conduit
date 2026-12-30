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
    install: 'Replace this file and keep its original as a backup until purged. After purge, restore is no longer possible. Stop external writers before proceeding.',
    restore: 'Restore originals in reverse installation order. Displaced files will be kept.',
    purge: 'Permanently delete the original backups. You will no longer be able to restore these files.',
    retire: 'Permanently delete staged outputs only. Media files and reports will be kept.',
  }
  const labels = { install: 'Replace original', restore: 'Restore', retire: 'Delete staged outputs', purge: 'Delete backups' }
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
  let unknown = $state(false)
  let expired = $state(false)
  let reviewId = ''
  $effect(() => {
    const id = review.reviewId
    const deadline = review.expires
    if (id !== reviewId) {
      reviewId = id
      typed = ''
      error = ''
      unknown = false
      acknowledged.clear()
    }
    const remaining = deadline - Date.now()
    expired = remaining <= 0
    if (remaining <= 0) return
    const timer = window.setTimeout(() => expired = true, Math.min(2147483647, remaining))
    return () => clearTimeout(timer)
  })

  function transportFailure(reason: unknown) {
    if (reason instanceof TypeError) return true
    if (typeof reason === 'object' && reason !== null && 'name' in reason) {
      if (['AbortError', 'NetworkError', 'SyntaxError'].includes(String(reason.name))) return true
    }
    return reason instanceof Error && /^Server request failed \(\d+\)$/.test(reason.message)
  }

  function submit() {
    if (Date.now() >= review.expires) {
      expired = true
      return
    }
    if (busy) return
    error = ''
    unknown = false
    return action('changes', async () => {
      let id: number
      try {
        const result = await api<{ id: number }>('/changes', {
          reviewId: review.reviewId, acknowledgedArtifactIds: [...acknowledged],
        }, 'POST', null)
        id = result.id
      } catch (reason) {
        if (transportFailure(reason)) {
          unknown = true
          throw new Error('Outcome unknown.')
        }
        throw reason
      }
      started(id)
    }, operation === 'install' ? 'Replacement submitted. Check the outcome in Changes & backups.' : 'Batch submitted. Check each file for the outcome.', text => {
      if (!unknown) error = text
    })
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
          <label class="row mt-2"><input type="checkbox" disabled={busy || expired} checked={acknowledged.has(item.artifactId)}
            onchange={event => event.currentTarget.checked ? acknowledged.add(item.artifactId) : acknowledged.delete(item.artifactId)} />I accept these warnings and removals for #{item.artifactId}.</label>
        {/if}
      </section>
    {/each}
    {#if expired}<p role="alert" class="error">Review expired. Close and review again.</p>
    {:else if blocked}<p class="error">Resolve the blockers and request another review.</p>
    {:else}
      <p class="hint">Review expires {date(review.expires)}.</p>
      {#if typeCount}<label>Type {size} to confirm the count<input type="text" inputmode="numeric" autocomplete="off" bind:value={typed} disabled={busy || expired} /></label>{/if}
    {/if}
    {#if busy}<p role="status" class="notice">Verifying files and safety checks…</p>{/if}
    {#if unknown}
      <p role="alert" class="error">Outcome unknown. Check <a class="link" href="#changes">Changes &amp; backups</a> before trying again.</p>
    {:else if error}
      <p role="alert" class="error">{error}</p>
    {/if}
    <p class="hint">Confirmation is subject to final filesystem and capacity rechecks.</p>
    <div class="actions">
      <button class="btn" disabled={busy} onclick={close}>Cancel</button>
      <button class="btn danger" disabled={busy || expired || blocked || unknown || !!error || required.length !== acknowledged.size || (typeCount && typed !== String(size))} onclick={submit}>{busy ? 'Verifying…' : operation === 'install' ? 'Confirm replacement' : `${labels[operation]} (${size})`}</button>
    </div>
  </div>
</Dialog>
