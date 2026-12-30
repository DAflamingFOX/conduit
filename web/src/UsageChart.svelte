<script lang="ts">
  import type { UsageSample } from './types'

  let { samples, now, unavailable = false }: {
    samples: UsageSample[]
    now: number
    unavailable?: boolean
  } = $props()

  const windowMs = 60_000
  const width = 240
  const height = 36
  const pad = 2

  const visible = $derived(samples.filter(sample => sample.time >= now - windowMs && sample.time <= now))
  const x = (time: number) => pad + ((time - (now - windowMs)) / windowMs) * (width - 2 * pad)
  const y = (value: number, max: number) => {
    const ratio = max > 0 ? Math.min(1, Math.max(0, value / max)) : 0
    return pad + (1 - ratio) * (height - 2 * pad)
  }
  const cpu = $derived(visible.map(sample => ({ x: x(sample.time), y: y(sample.cpuPercent, 100) })))
  const memoryMax = $derived(Math.max(1_000_000_000, 1.1 * visible.reduce((max, sample) => Math.max(max, sample.memoryBytes), 0)))
  const ram = $derived(visible.map(sample => ({ x: x(sample.time), y: y(sample.memoryBytes, memoryMax) })))
  const points = (series: { x: number; y: number }[]) => series.map(point => `${point.x},${point.y}`).join(' ')
  const timeFormat = new Intl.DateTimeFormat(undefined, { timeStyle: 'medium' })

  let hoverTime = $state<number | null>(null)
  const hoverSample = $derived.by(() => {
    if (hoverTime == null || !visible.length) return
    let nearest = visible[0]
    for (const sample of visible) {
      if (Math.abs(sample.time - hoverTime) < Math.abs(nearest.time - hoverTime)) nearest = sample
    }
    return nearest
  })
  const hoverX = $derived(hoverSample ? x(hoverSample.time) : null)
  const memoryLabels = $derived([memoryMax, memoryMax / 2, 0].map(memoryLabel))

  function memoryLabel(bytes: number) {
    if (bytes === 0) return '0'
    if (bytes >= 1e9) return `${+(bytes / 1e9).toFixed(2)} GB`
    if (bytes >= 1e6) return `${+(bytes / 1e6).toFixed(1)} MB`
    return `${Math.round(bytes / 1e3)} KB`
  }

  function inspect(event: PointerEvent) {
    const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
    if (!rect.width) return
    const ratio = Math.min(1, Math.max(0, (event.clientX - rect.left) / rect.width))
    hoverTime = now - windowMs + ratio * windowMs
  }
</script>

{#if unavailable}
  <p class="hint">Usage unavailable</p>
{:else}
  <div class="stack gap-2" role="group" aria-label="CPU and memory usage over the last 60 seconds" onpointerleave={() => hoverTime = null}>
    <div class="row gap-3 text-xs text-muted">
      <span class="row gap-1.5"><span class="size-2 rounded-full bg-accent"></span>CPU</span>
      <span class="row gap-1.5"><span class="size-2 rounded-full bg-blue-600"></span>RAM</span>
    </div>
    {#if !visible.length}
      <p class="hint">Collecting…</p>
    {:else}
      <div class="stack gap-1.5">
        <div class="grid grid-cols-[3.25rem_minmax(0,1fr)] items-stretch gap-2">
          <div class="flex flex-col justify-between text-right text-[10px] leading-none text-muted" aria-hidden="true">
            <span>100%</span><span>50%</span><span>0%</span>
          </div>
          <div class="relative h-10 cursor-crosshair" role="img" aria-label="CPU usage plot" onpointermove={inspect} onpointerdown={inspect}>
            <svg viewBox="0 0 {width} {height}" preserveAspectRatio="none" class="h-10 w-full text-accent" aria-hidden="true">
              <line x1={pad} x2={width - pad} y1={y(100, 100)} y2={y(100, 100)} stroke="currentColor" stroke-opacity=".16" vector-effect="non-scaling-stroke" />
              <line x1={pad} x2={width - pad} y1={y(50, 100)} y2={y(50, 100)} stroke="currentColor" stroke-opacity=".16" vector-effect="non-scaling-stroke" />
              <line x1={pad} x2={width - pad} y1={y(0, 100)} y2={y(0, 100)} stroke="currentColor" stroke-opacity=".16" vector-effect="non-scaling-stroke" />
              {#if hoverX != null}
                <line x1={hoverX} x2={hoverX} y1={pad} y2={height - pad} stroke="currentColor" stroke-opacity=".5" stroke-dasharray="2 2" vector-effect="non-scaling-stroke" />
              {/if}
              {#if cpu.length === 1}
                <circle cx={cpu[0].x} cy={cpu[0].y} r="2.5" fill="currentColor" />
              {:else if cpu.length > 1}
                <polyline points={points(cpu)} fill="none" stroke="currentColor" stroke-width="1.5" vector-effect="non-scaling-stroke" stroke-linecap="round" stroke-linejoin="round" />
              {/if}
              {#if hoverSample}
                <circle cx={hoverX ?? 0} cy={y(hoverSample.cpuPercent, 100)} r="3" fill="currentColor" stroke="white" stroke-width="1" vector-effect="non-scaling-stroke" />
              {/if}
            </svg>
          </div>
        </div>
        <div class="grid grid-cols-[3.25rem_minmax(0,1fr)] items-stretch gap-2">
          <div class="flex flex-col justify-between text-right text-[10px] leading-none text-muted" aria-hidden="true">
            {#each memoryLabels as label}<span>{label}</span>{/each}
          </div>
          <div class="relative h-10 cursor-crosshair" role="img" aria-label="Memory usage plot" onpointermove={inspect} onpointerdown={inspect}>
            <svg viewBox="0 0 {width} {height}" preserveAspectRatio="none" class="h-10 w-full text-blue-600" aria-hidden="true">
              <line x1={pad} x2={width - pad} y1={y(memoryMax, memoryMax)} y2={y(memoryMax, memoryMax)} stroke="currentColor" stroke-opacity=".16" vector-effect="non-scaling-stroke" />
              <line x1={pad} x2={width - pad} y1={y(memoryMax / 2, memoryMax)} y2={y(memoryMax / 2, memoryMax)} stroke="currentColor" stroke-opacity=".16" vector-effect="non-scaling-stroke" />
              <line x1={pad} x2={width - pad} y1={y(0, memoryMax)} y2={y(0, memoryMax)} stroke="currentColor" stroke-opacity=".16" vector-effect="non-scaling-stroke" />
              {#if hoverX != null}
                <line x1={hoverX} x2={hoverX} y1={pad} y2={height - pad} stroke="currentColor" stroke-opacity=".5" stroke-dasharray="2 2" vector-effect="non-scaling-stroke" />
              {/if}
              {#if ram.length === 1}
                <circle cx={ram[0].x} cy={ram[0].y} r="2.5" fill="currentColor" />
              {:else if ram.length > 1}
                <polyline points={points(ram)} fill="none" stroke="currentColor" stroke-width="1.5" vector-effect="non-scaling-stroke" stroke-linecap="round" stroke-linejoin="round" />
              {/if}
              {#if hoverSample}
                <circle cx={hoverX ?? 0} cy={y(hoverSample.memoryBytes, memoryMax)} r="3" fill="currentColor" stroke="white" stroke-width="1" vector-effect="non-scaling-stroke" />
              {/if}
            </svg>
          </div>
        </div>
        <div class="grid grid-cols-[3.25rem_minmax(0,1fr)] gap-2 text-[10px] leading-none text-muted" aria-hidden="true">
          <span></span>
          <div class="flex justify-between"><span>-60s</span><span>-30s</span><span>now</span></div>
        </div>
      </div>
      <p class="min-h-4 text-xs text-slate-600" aria-live="polite">
        {#if hoverSample}
          <strong>{timeFormat.format(hoverSample.time)}</strong> · CPU {hoverSample.cpuPercent.toFixed(1)}% · RAM {memoryLabel(hoverSample.memoryBytes)}
        {:else}
          <span class="hint">Hover over the graph for sampled values.</span>
        {/if}
      </p>
    {/if}
  </div>
{/if}
