<script lang="ts">
  import { onDestroy } from 'svelte'
  import { SvelteMap } from 'svelte/reactivity'
  import { action, api, app } from './api.svelte'
  import Changes from './Changes.svelte'
  import ChangeReview from './ChangeReview.svelte'
  import { count } from './format'
  import type { ChangeAction, Review, Snapshot } from './types'
  import Header from './Header.svelte'

  let { data, section }: { data: Snapshot; section?: string } = $props()
  const batchId = $derived(section && /^[1-9]\d*$/.test(section) ? Number(section) : 0)
  let filters = $derived(section === 'attention' ? 'state=attention' : '')
  const selected = new SvelteMap<number, { id: number; path?: string }>()
  const enabled = $derived(data.settings.replacementEnabled)
  const busy = $derived(app.pending.has('preview'))
  const controller = new AbortController()
  let preview = $state.raw<{ review: Review; operation: ChangeAction; staged: Map<number, string> }>()
  onDestroy(() => controller.abort())

  function filter(event: SubmitEvent & { currentTarget: HTMLFormElement }) {
    event.preventDefault()
    const params = new URLSearchParams()
    new FormData(event.currentTarget).forEach((value, key) => {
      if (value) params.set(key, String(value))
    })
    filters = params.toString()
    selected.clear()
  }

  function review(operation: Exclude<ChangeAction, 'install'>) {
    const values = [...selected.values()]
    const artifactIds = values.map(item => item.id)
    const staged = new Map(values.flatMap(item => item.path ? [[item.id, item.path] as const] : []))
    return action('preview', async () => {
      try {
        const review = await api<Review>('/changes/preview', { action: operation, artifactIds }, 'POST', controller.signal)
        if (controller.signal.aborted) return
        preview = { operation, review, staged }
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
    Select #{id} for restore or purge
  </label>
{/snippet}

<Header title="Changes & backups" subtitle="Installed replacements, original backups and restore records." />
<div class="row mb-4 flex-wrap">
  <a class="btn" href="#changes/attention">Needs attention{data.attentionCount ? ` (${count(data.attentionCount)})` : ''}</a>
  <a class="btn" href="#review">Review replacements ({count(data.pendingReplacements)})</a>
  {#if !enabled}<a href="#settings" class="link">Replacement disabled</a>{/if}
</div>

{#if !batchId}
  <form class="panel pad mb-4 grid items-end gap-3 sm:grid-cols-3 lg:grid-cols-5" onsubmit={filter}>
    <label>Workflow ID<input type="number" name="workflowId" min="1" /></label>
    <label>Version<input type="number" name="version" min="1" /></label>
    <label>Analysis ID<input type="number" name="analysisId" min="1" /></label>
    <label>State<select name="state" value={section === 'attention' ? 'attention' : ''}>
      <option value="">All states</option>
      {#each ['installed', 'restored', 'purged', 'legacy', 'attention', 'reserved', 'prepared', 'exchanged', 'verified', 'committed', 'reverted', 'skipped', 'failed'] as phase}
        <option value={phase}>{phase}</option>
      {/each}
    </select></label>
    <button class="btn" disabled={busy}>Apply filters</button>
  </form>
{/if}

{#if selected.size}
  <div class="panel pad sticky top-2 z-10 mb-4 flex flex-wrap items-center gap-3">
    <strong>{selected.size} of 100 selected across pages</strong>
    <button class="btn small" disabled={busy} onclick={() => selected.clear()}>Clear</button>
    <button class="btn small" disabled={busy || !enabled} onclick={() => review('restore')}>Review restore</button>
    <button class="btn small danger" disabled={busy || !enabled} onclick={() => review('purge')}>Review purge</button>
  </div>
{/if}
{#if preview}
  <ChangeReview {...preview} close={() => preview = undefined} {started} />
{/if}
{#key filters}<Changes revision={data.changeRevision} {filters} {batchId} {select} />{/key}
