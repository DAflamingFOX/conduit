<script lang="ts">
  import type { Finding, StreamLabel } from './types'
  import { bytes, count, elapsed, percent, savings } from './format'
  import Badge from './Badge.svelte'

  let { title, items, expanded = false }: { title: string; items: Finding[]; expanded?: boolean } = $props()
  const actions = { drop: 'Removed', mix: 'Added mix', copy: 'Retained', convert: 'Converted', encode: 'Encoded' }
  const streams = $derived(items?.find(item => item.kind === 'streams' && item.data?.tracks?.some(track => track.before)))
  const ordered = $derived(expanded && streams ? [streams, ...items.filter(item => item !== streams)] : items)
  const tracks = $derived(streams?.data?.tracks?.slice().sort((a, b) => Number(b.action === 'drop') - Number(a.action === 'drop')))

  function describe(stream: StreamLabel) {
    return [
      `#${stream.index} ${stream.codec}`, stream.language, stream.title, stream.channels && `${stream.channels} ch`,
      stream.layout, stream.width && `${stream.width}×${stream.height}`, stream.pixelFormat, stream.hdr, ...stream.flags ?? [],
    ].filter(Boolean).join(' · ')
  }
  const failures = $derived(items?.filter(item => item.status === 'fail').length)
  const labels: Record<string, string> = {
    meanSSIM: 'Mean SSIM', worstSSIM: 'Worst SSIM', p01SSIM: '1st percentile SSIM', sceneSSIM: 'Worst scene SSIM',
    crf: 'CRF', gop: 'GOP', elapsedMs: 'Elapsed',
  }

  function label(key: string) {
    return labels[key] ?? key.replace(/([a-z])([A-Z])/g, '$1 $2').replace(/^./, first => first.toUpperCase())
  }

  function measurement(key: string, value: unknown) {
    if (value == null) return 'unknown'
    if (typeof value === 'number') {
      if (key.endsWith('SSIM')) return percent(value)
      if (key === 'elapsedMs') return elapsed(value)
      if (/bytes$/i.test(key)) return `${count(value)} B`
      if (key.endsWith('Ms')) return `${value} ms`
    }
    if (typeof value === 'boolean') return value ? 'yes' : 'no'
    return typeof value === 'object' ? JSON.stringify(value) : String(value)
  }
</script>

{#if items?.length}
  <details class="mt-3 border-t border-line pt-3 text-[13px] break-path" open={expanded || failures > 0}>
    <summary><strong>{title}</strong> · {count(items.length)} checks
      {#if failures}<span class="ml-2 text-rose-700">{count(failures)} failed</span>{/if}
    </summary>
    <ol class="mt-2 divide-y divide-line">
      {#each ordered as item}
        {const data = $derived(item.data)}
        <li class="py-2">
          <div class="row flex-wrap">
            <Badge status={item.status} />
            <strong>{item.step} · {item.kind === 'hdr' ? 'HDR' : label(item.kind)}{#if data?.trial} {data.trial} of {data.maxTrials}{/if}</strong>
            <span>{item.reason}</span>
          </div>
          {#if data}
            {#if item === streams}
              <ul class="mt-2 divide-y divide-line rounded-lg bg-slate-50 px-3">
                {#each tracks ?? [] as track}
                  <li class="py-3">
                    <strong class={{ 'text-rose-700': track.action === 'drop' }}>{actions[track.action]} {track.kind}</strong>
                    {#if track.before}<p>Original: {describe(track.before)}</p>{/if}
                    {#if track.after}<p>Result: {describe(track.after)}</p>{/if}
                    <p class="hint">{track.reason}</p>
                    {#if track.kind === 'video' && track.beforeBytes != null && track.afterBytes != null}
                      <p>Video payload: {bytes(track.beforeBytes)} → {bytes(track.afterBytes)} · Savings: {savings(track.beforeBytes - track.afterBytes)}</p>
                    {/if}
                  </li>
                {/each}
              </ul>
              <p class="mt-2">Chapters: {data.beforeChapters} → {data.afterChapters}</p>
              {#if data.beforeBytes != null && data.afterBytes != null}
                <p>Whole file: {bytes(data.beforeBytes)} → {bytes(data.afterBytes)} · Savings: {savings(data.beforeBytes - data.afterBytes)}</p>
              {/if}
            {:else if item.kind === 'quality' && data.copied}
              <p>Not applicable — video copied</p>
            {:else if item.kind === 'quality' && data.worst && data.mean != null}
              <p>Mean SSIM: {percent(data.mean)} · Worst SSIM: {percent(data.worst.score)} at {data.worst.time} s (#{data.worst.ordinal}) · Frames below 80%: {data.count}</p>
            {:else}
              <dl class="mt-1 flex flex-wrap gap-x-4 gap-y-1">
                {#each Object.entries(data) as [key, value]}
                  {#if !['tracks', 'scenes', 'trial', 'maxTrials'].includes(key)}
                    <div><dt class="inline text-muted">{label(key)}: </dt><dd class="inline">{measurement(key, value)}</dd></div>
                  {/if}
                {/each}
              </dl>
            {/if}
            {#if item !== streams && data.tracks?.length}
              <ul class="mt-2 divide-y divide-line rounded-lg bg-slate-50 px-3">
                {#each data.tracks as track}
                  <li class="py-2">
                    <strong>#{track.index} {track.kind} · {track.action}{#if track.outputIndex != null} → #{track.outputIndex}{/if}</strong>
                    <span class="hint"> · {track.beforeBytes == null ? 'unknown' : `${count(track.beforeBytes)} B`} → {track.action === 'drop' ? 'removed' : track.afterBytes == null ? 'unknown' : `${count(track.afterBytes)} B`}</span>
                    <p>{track.reason}</p>
                  </li>
                {/each}
              </ul>
            {/if}
            {#if data.scenes?.length}
              <p class="mt-2 font-semibold">Lowest-scoring scenes</p>
              <ul>
                {#each data.scenes as scene}
                  <li>{scene.start.toFixed(3)}–{scene.end.toFixed(3)} s · {count(scene.frames)} frames · Mean SSIM {measurement('meanSSIM', scene.meanSSIM)}</li>
                {/each}
              </ul>
            {/if}
            {#if item.kind === 'trial' && data.sourceBytes != null && data.outputBytes != null}
              <p class="hint">Video packet sizes only, not whole-file savings.</p>
            {/if}
          {/if}
        </li>
      {/each}
    </ol>
  </details>
{:else}
  <p class="hint mt-2">{title}: unavailable</p>
{/if}
