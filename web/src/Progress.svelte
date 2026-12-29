<script lang="ts">
  import type { Job } from './types'
  import Badge from './Badge.svelte'
  let { job }: { job: Job } = $props()
  const percent = $derived(Math.round(job.progress * 100))
</script>

{#if job.status === 'running'}
  <div class="min-w-24">
    <div class="mb-1.5 flex justify-between gap-2 text-xs font-medium">
      <span class="min-w-0 break-path text-muted">{job.step || 'Running'}</span>{percent}%
    </div>
    <div role="progressbar" aria-label="Job progress" aria-valuenow={percent} class="h-1.5 overflow-hidden rounded-full bg-slate-100">
      <div class="h-full rounded-full bg-teal-600 transition-[width]" style:width="{percent}%"></div>
    </div>
  </div>
{:else}
  <Badge status={job.status} />
{/if}
