<script lang="ts">
  import { onDestroy } from 'svelte'
  import { ArrowLeft, LoaderCircle } from '@lucide/svelte'
  import { api, message } from './api.svelte'
  import { date } from './format'
  import type { Comparison, Review } from './types'
  import Players from './Players.svelte'
  import Findings from './Findings.svelte'
  import ChangeReview from './ChangeReview.svelte'

  let { id, revision, enabled }: { id: number; revision: string; enabled: boolean } = $props()
  const base = $derived(`/replacements/${id}`)
  const controller = new AbortController()
  let comparison = $state.raw<Comparison>()
  let review = $state.raw<Review>()
  let attested = $state(false)
  let error = $state('')
  let previewing = $state(false)
  let retry = $state(0)
  onDestroy(() => controller.abort())

  function invalidate(reason: string) {
    comparison = undefined
    attested = false
    error = reason
  }

  $effect(() => {
    void retry
    error = ''
    api<Comparison>(`${base}/compare`, {}, 'POST', controller.signal).then(result => {
      if (!result.handle) invalidate(result.blocked || 'Comparison unavailable.')
      else comparison = result
    }, reason => invalidate(message(reason)))
  })

  $effect(() => {
    if (!comparison) return
    const deadline = comparison.expires
    if (Date.now() >= deadline) {
      invalidate('Comparison expired.')
      return
    }
    const timer = window.setTimeout(() => invalidate('Comparison expired.'), deadline - Date.now())
    return () => clearTimeout(timer)
  })

  async function preview() {
    if (!comparison || !attested || previewing) return
    if (Date.now() >= comparison.expires) {
      invalidate('Comparison expired.')
      return
    }
    const { handle } = comparison
    // Creating a final review consumes the handle. Stop all media and page requests first.
    previewing = true
    comparison = undefined
    attested = false
    try {
      const result = await api<Review>(`${base}/preview`, { handle, attested: true }, 'POST', controller.signal)
      if (result.items.length !== 1 || result.items[0].artifactId !== id) throw new Error('Unexpected replacement review.')
      review = result
    } catch (reason) {
      invalidate(message(reason))
    } finally {
      previewing = false
    }
  }
</script>

<a class="link mb-4" href="#review"><ArrowLeft size={15} />Back to review</a>
<div class="stack">
  <h1>Compare replacement</h1>
  {#if comparison}
    <div class="break-path">
      <h2>{comparison.path}</h2>
      <p class="hint">Artifact #{id} · Comparison expires {date(comparison.expires)}</p>
    </div>
    <Players {comparison} {revision} {invalidate} endpoint="{base}/{comparison.handle}" />
    <section class="panel pad">
      <h2>Measured changes</h2>
      <Findings title="Server validation" items={comparison.findings} expanded />
    </section>
    <div class="panel pad stack">
      {#if comparison.blocked || !enabled}
        <p class="notice">Read only: {comparison.blocked || 'Replacement is disabled.'}</p>
        <button class="btn justify-self-start" onclick={() => { comparison = undefined; retry++ }}>Check again</button>
      {:else}
        <label class="check"><input type="checkbox" bind:checked={attested} />I reviewed the original, the staged result and the measured changes, in this browser or locally.</label>
        <p class="hint">Approval is subject to final filesystem and capacity rechecks. The next step shows the final safety checks. Leaving without confirmation keeps the original untouched.</p>
        <div class="actions">
          <a href="#review" class="btn">Cancel</a>
          <button class="btn primary" disabled={!attested} onclick={preview}>Approve and replace</button>
        </div>
      {/if}
    </div>
  {:else if review}
    <ChangeReview {review} staged={new Map()} operation="install" close={() => location.hash = 'review'}
      started={batch => { if (!controller.signal.aborted) location.hash = `history/${batch}` }} />
  {:else if error}
    <p class="error" role="alert">{error}</p>
    <button class="btn justify-self-start" onclick={() => retry++}>Compare again</button>
  {:else}
    <p class="row" role="status"><LoaderCircle size={18} class="animate-spin" />{previewing ? 'Checking replacement safeguards…' : 'Verifying both files and review evidence…'}</p>
    <a href="#review" class="btn justify-self-start">Cancel</a>
  {/if}
</div>
