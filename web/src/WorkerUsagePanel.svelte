<script lang="ts">
  import { ArrowRight, Server } from '@lucide/svelte'
  import { api } from './api.svelte'
  import type { Snapshot, UsageSample } from './types'
  import Badge from './Badge.svelte'
  import Empty from './Empty.svelte'
  import UsageChart from './UsageChart.svelte'

  let { data }: { data: Snapshot } = $props()
  const registered = $derived(data.workers.filter(worker => worker.registered))
  let usage = $state.raw<Record<string, UsageSample[]>>()
  let now = $state(Date.now())

  $effect(() => {
    const controller = new AbortController()
    let timer: number | undefined
    async function poll() {
      try {
        const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(5000)])
        const result = await api<Record<string, UsageSample[]>>('/workers/usage', undefined, 'GET', signal)
        if (controller.signal.aborted) return
        usage = result
      } catch {
        // Keep the latest successful response while the poll recovers.
      } finally {
        if (!controller.signal.aborted) {
          now = Date.now()
          timer = window.setTimeout(poll, 1000)
        }
      }
    }
    poll()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  })
</script>

<section class="panel min-w-0">
  <div class="panel-head">
    <h2>Worker usage</h2>
    <a class="link" href="#workers">View workers <ArrowRight size={15} /></a>
  </div>
  {#if !registered.length}
    <Empty icon={Server} title="No registered workers" text="Connect a worker to see live CPU and memory usage.">
      <a class="link" href="#workers">View workers</a>
    </Empty>
  {:else}
    <div class="divide-y divide-line">
      {#each registered as worker (worker.id)}
        {const samples = $derived(usage?.[worker.id] ?? [])}
        {const latest = $derived(samples[samples.length - 1])}
        {const unavailable = $derived(usage !== undefined && !Object.hasOwn(usage, worker.id))}
        <article class="pad">
          <div class="row flex-wrap justify-between gap-2">
            <div class="row min-w-0">
              <strong class="break-path">{worker.name}</strong>
              <Badge status={!worker.online ? 'offline' : worker.paused ? 'paused' : 'online'} />
            </div>
            {#if latest}
              <div class="row gap-3 text-sm font-medium">
                <span>CPU {latest.cpuPercent.toFixed(1)}%</span>
                <span>RAM {(latest.memoryBytes / 1e9).toFixed(2)} GB</span>
              </div>
            {/if}
          </div>
          <div class="mt-3">
            <UsageChart {samples} {now} {unavailable} />
          </div>
        </article>
      {/each}
    </div>
  {/if}
</section>
