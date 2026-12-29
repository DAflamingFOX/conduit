<script lang="ts">
  import { onMount } from 'svelte'
  import { Download, Pause, Play, RotateCcw } from '@lucide/svelte'
  import type { Comparison, Frame } from './types'
  import { count, percent } from './format'
  import { Page, pageSize } from './page.svelte'
  import PageBar from './PageBar.svelte'

  let { comparison, endpoint, revision, invalidate }: {
    comparison: Comparison; endpoint: string; revision: string; invalidate: (reason: string) => void
  } = $props()
  const quality = $derived(comparison.quality)
  const frames = new Page<Frame>(() => `${endpoint}/frames`, () => revision)
  const names = ['Original', 'Result']
  const offsets = $derived([comparison.sourceOffset, comparison.resultOffset])
  const videos: HTMLVideoElement[] = []
  let panel: HTMLElement
  let duration = $state(0)
  let time = $state(0)
  let playing = $state(false)
  let audio = $state(0)
  let unsupported = $state(false)
  let status = $state('')
  let selected = $state<Frame>()
  let generation = 0

  // A media error can mean unsupported codecs or loss of access. The frames
  // endpoint also checks the current pair, including when the video was copied.
  $effect(() => {
    if (frames.error) invalidate(frames.error)
    else if (!frames.loading && (frames.total !== quality.count ||
      frames.items.length !== Math.min(pageSize, frames.total - (frames.number - 1) * pageSize))) {
      invalidate('Frame evidence is incomplete.')
    }
  })

  onMount(() => {
    const timer = window.setInterval(() => frames.reload++, 60000)
    const pair = [...videos]
    return () => {
      clearInterval(timer)
      generation++
      for (const video of pair) {
        video.pause()
        video.removeAttribute('src')
        video.load()
      }
    }
  })

  function clock(seconds: number) {
    const ms = Math.round(seconds * 1000)
    const pad = (value: number) => String(value).padStart(2, '0')
    return `${pad(Math.floor(ms / 3600000))}:${pad(Math.floor(ms / 60000) % 60)}:${pad(Math.floor(ms / 1000) % 60)}.${String(ms % 1000).padStart(3, '0')}`
  }

  function pause(reason = '') {
    generation++
    playing = false
    status = reason
    for (const video of videos) video.pause()
  }

  function failure() {
    pause()
    unsupported = true
    frames.reload++
  }

  function ready() {
    if (!videos.every(video => video.readyState >= HTMLMediaElement.HAVE_METADATA && Number.isFinite(video.duration))) return
    duration = Math.min(...videos.map((video, i) => video.duration - offsets[i]))
    if (!videos.every(video => video.videoWidth && video.videoHeight) || duration <= 0) failure()
    else seek(selected?.time ?? time)
  }

  function seek(seconds: number) {
    pause()
    time = Math.max(0, Math.min(duration, seconds))
    videos.forEach((video, i) => video.currentTime = time + offsets[i])
  }

  async function play() {
    if (!duration) return
    if (time >= duration) seek(0)
    const current = ++generation
    playing = true
    status = ''
    try {
      await Promise.all(videos.map(video => video.play()))
    } catch (reason) {
      if (current !== generation) return
      if (typeof reason === 'object' && reason !== null && 'name' in reason && String(reason.name) === 'NotSupportedError') failure()
      else pause('Playback failed. Try again or compare locally.')
    }
  }

  function finish() {
    time = duration
    pause()
  }

  function sync() {
    if (!playing || videos.some(video => video.seeking)) return
    time = Math.max(0, Math.min(duration, videos[0].currentTime - offsets[0]))
    if (time >= duration) finish()
    else if (Math.abs(videos[1].currentTime - offsets[1] - time) > 0.12) {
      videos[1].currentTime = time + offsets[1]
    }
  }

  function inspect(frame: Frame, replay = false) {
    selected = frame
    if (duration && !unsupported) {
      seek(frame.time - (replay ? 3 : 0))
      if (replay) void play()
      panel.scrollIntoView({ block: 'start' })
    }
  }
</script>

<section class="panel scroll-mt-20 lg:scroll-mt-3" bind:this={panel} aria-label="Playback comparison">
  <div class="grid md:grid-cols-2 md:divide-x md:divide-line">
    {#each ['source', 'result'] as side, i}
      <div class="min-w-0">
        <div class="row flex-wrap justify-between px-4 py-3">
          <h2>{names[i]}</h2>
          <a class="link" href="/api{endpoint}/{side}?download=1" download><Download size={14} />Download {names[i].toLowerCase()}</a>
        </div>
        <!-- svelte-ignore a11y_media_has_caption (Unmodified library files; no external captions are supplied.) -->
        <video class="aspect-video w-full bg-black object-contain" aria-label={names[i]} playsinline preload="metadata"
          src="/api{endpoint}/{side}" muted={audio !== i} bind:this={videos[i]}
          onloadedmetadata={ready} onerror={failure} onended={finish}
          ontimeupdate={i === 0 ? sync : undefined}
          onpause={event => { if (playing && event.currentTarget.paused) pause() }}
          onwaiting={({ currentTarget }) => {
            if (playing && !currentTarget.seeking && currentTarget.readyState < HTMLMediaElement.HAVE_FUTURE_DATA) {
              pause('Buffering paused both files. Press Play to resume.')
            }
          }}></video>
      </div>
    {/each}
  </div>
  <div class="pad space-y-3">
    {#if unsupported}
      <p class="notice" role="status">Browser playback unavailable. Download both files to compare locally.</p>
    {:else}
      <div class="row flex-wrap justify-between">
        <button class="btn primary" disabled={!duration} onclick={() => playing ? pause() : play()}>
          {#if playing}<Pause />Pause{:else}<Play />Play{/if}
        </button>
        <span class="text-xs">{clock(time)} / {clock(duration)}</span>
        <label class="row">Listen to<select bind:value={audio}><option value={0}>Original</option><option value={1}>Result</option><option value={-1}>Muted</option></select></label>
      </div>
      <p class="hint">Listen to chooses which file you hear, not an audio track. Audio tracks may be silent or unsupported in this browser; download both files to compare locally.</p>
      <input type="range" aria-label="Seek both videos" min="0" max={duration} step="0.001" value={time} disabled={!duration} class="accent-accent" oninput={event => seek(event.currentTarget.valueAsNumber)} />
      {#if status}<p role="status" class="notice">{status}</p>{/if}
    {/if}
    <p class="hint">Browser seeking is approximate. If video or audio is missing or unsupported, download both files and compare locally using a compatible player. Times are relative to the first video frame.</p>
    {#if offsets[0] || offsets[1]}<p class="hint">Video starts: original +{offsets[0]} s · result +{offsets[1]} s</p>{/if}
  </div>
</section>

<section class="panel">
  <div class="panel-head">
    <div>
      <h2>Video quality · SSIM</h2>
      {#if quality.copied}<p class="hint">Not applicable — video copied</p>
      {:else}
        <p class="mt-1">Mean <strong>{percent(quality.mean)}</strong> · Worst <strong>{percent(quality.worst.score)}</strong> at {clock(quality.worst.time)} (#{quality.worst.ordinal})</p>
      {/if}
    </div>
    {#if !quality.copied}<button class="btn small" onclick={() => inspect(quality.worst)}>Jump to worst</button>{/if}
  </div>
  {#if !quality.copied}
    {#if selected}
      <div class="row flex-wrap justify-between bg-teal-50 px-4 py-3 text-sm">
        <strong>Frame #{selected.ordinal} · {clock(selected.time)} · {percent(selected.score)}</strong>
        <button class="btn small" disabled={!duration || unsupported} onclick={() => inspect(selected!, true)}><RotateCcw />Replay from 3 s earlier</button>
      </div>
    {/if}
    <h3 class="px-4 py-3">Frames below 80% · {count(quality.count)}</h3>
    {#if frames.items.length}
      <ol class="grid max-h-72 divide-y divide-line overflow-y-auto border-t border-line">
        {#each frames.items as frame (frame.ordinal)}
          <li><button class="row w-full flex-wrap justify-between px-4 py-2 text-sm hover:bg-slate-50 aria-pressed:bg-teal-50" aria-pressed={selected?.ordinal === frame.ordinal} onclick={() => inspect(frame)}>
            <span>#{frame.ordinal}</span><span class="link">{clock(frame.time)}</span><span>{percent(frame.score)}</span>
          </button></li>
        {/each}
      </ol>
    {/if}
    <PageBar page={frames} />
  {/if}
</section>
