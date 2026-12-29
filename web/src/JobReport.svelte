<script lang="ts">
  import type { Snippet } from 'svelte'
  import { api, message } from './api.svelte'
  import type { Job, JobReport } from './types'

  let { job, children }: { job: Job; children: Snippet<[JobReport | undefined]> } = $props()
  let report = $state.raw<JobReport>()
  let error = $state('')
  let retry = $state(0)
  const revision = $derived(`${job.id}:${job.finished}:${job.artifacts.map(a => `${a.id}:${a.backupState}:${a.retired}:${a.backupExpires}`)}`)
  const endpoint = $derived(`/jobs/${job.id}/report`)

  $effect(() => {
    void revision
    void retry
    report = undefined
    error = ''
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)])
    api<JobReport>(endpoint, undefined, 'GET', signal).then(result => {
      if (!controller.signal.aborted) report = result
    }).catch(reason => { if (!controller.signal.aborted) error = message(reason) })
    return () => controller.abort()
  })
</script>

{#if error}
  <div class="error flex-wrap" role="alert">Could not load report: {error}<button class="btn small" onclick={() => retry++}>Retry</button></div>
{:else if !report}
  <p class="hint" role="status">Loading report…</p>
{/if}
{@render children(report)}
