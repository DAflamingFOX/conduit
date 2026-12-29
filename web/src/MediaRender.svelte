<script lang="ts">
  import { untrack } from 'svelte'
  import { readProfiles } from './render'
  import VideoProfiles from './VideoProfiles.svelte'

  let { processor, config = $bindable() }: { processor: string; config: Record<string, string> } = $props()
  const mp4 = $derived(config.container === 'mp4')

  // Reset drafts when switching nodes, not when a keystroke updates the config.
  function inspectorDraft(kind: string, node: Record<string, string>) {
    const draft = $state({
      profiles: kind === 'media.video' ? untrack(() => readProfiles(node.videoProfiles)) : null,
      inputs: {} as Record<string, string>,
      mkvAttachments: undefined as string | undefined,
    })
    return draft
  }
  const draft = $derived(inspectorDraft(processor, config))
  const language = String.raw`[A-Za-z]{2,3}(?:(?:-|_)[A-Za-z]{4})?(?:(?:-|_)(?:[A-Za-z]{2}|[0-9]{3}))?`
  const languages = `\\s*${language}\\s*(?:,\\s*${language}\\s*)*`
  const codecNames = String.raw`\s*[A-Za-z0-9_]{1,64}\s*(?:,\s*[A-Za-z0-9_]{1,64}\s*)*`

  function setContainer(value: string) {
    if (value === 'mp4') {
      draft.mkvAttachments = config.attachments
      config.attachments = 'false'
    } else if (draft.mkvAttachments === undefined) {
      delete config.attachments
    } else {
      config.attachments = draft.mkvAttachments
    }
    config.container = value
  }

  // A temporarily invalid value must not prevent saving after its mode is
  // switched off. Keep it visible when that control is opened again.
  function editInput(key: string, input: HTMLInputElement) {
    draft.inputs[key] = input.value
    if (!input.validity.valid || !input.value) delete config[key]
    else config[key] = input.type === 'number' ? String(input.valueAsNumber) : input.value
  }
</script>

{#snippet integer(key: string, title: string, initial: string, min: number, max: number)}
  <label>{title}
    <input type="number" {min} {max} step="1" required value={draft.inputs[key] ?? config[key] ?? initial}
      oninput={event => editInput(key, event.currentTarget)} />
    <span class="hint">{min}–{max}</span>
  </label>
{/snippet}

{#snippet toggle(key: string, title: string, initial: boolean, description: string, disabled = false)}
  <div>
    <label class="check">
      <input type="checkbox" {disabled} checked={!disabled && (config[key] ?? String(initial)) === 'true'}
        onchange={event => config[key] = String(event.currentTarget.checked)} />{title}
    </label>
    <p class="hint mt-1 ml-6">{description}</p>
  </div>
{/snippet}

{#snippet languageList(key: string, title: string, required: boolean)}
  <label>{title}
    <input {required} pattern={languages} spellcheck="false" placeholder={required ? 'Language codes' : 'Detect from metadata'}
      title="Enter comma-separated two- or three-letter ISO language codes, optionally with script or region."
      value={draft.inputs[key] ?? config[key] ?? ''} oninput={event => editInput(key, event.currentTarget)} />
    <span class="hint">{required ? 'Enter at least one' : 'Optional'} ISO language code. Separate with commas, e.g. en, fra, pt-BR. {required ? 'Use the unknown-language option for untagged tracks.' : 'Leave empty to use evidence from the source.'}</span>
  </label>
{/snippet}

{#snippet bypass(key: string, title: string)}
  <label>{title}
    <select value={config[key] ?? 'copy'} onchange={event => config[key] = event.currentTarget.value}>
      <option value="copy">Copy original video</option>
      {#if key === 'hdr'}<option value="hdr10">Encode supported HDR10</option>{/if}
      <option value="reject">Reject file</option>
    </select>
  </label>
{/snippet}

{#snippet threshold(key: string, title: string)}
  <label>{title}
    <input type="number" min="0" max="1" step="any" required value={config[key] ?? '0'}
      oninput={event => config[key] = event.currentTarget.value} />
  </label>
{/snippet}

{#snippet guard()}
  <label>Codecs to copy instead of encoding
    <input value={draft.inputs.skipCodecs ?? config.skipCodecs ?? ''} placeholder="No exclusions" spellcheck="false" pattern={codecNames}
      title="Comma-separated FFprobe codec names (letters, digits or underscores, up to 64 characters each)"
      oninput={event => editInput('skipCodecs', event.currentTarget)} />
    <span class="hint">Use comma-separated FFprobe codec names such as h264 or hevc, not encoder names.</span>
  </label>
  {@render bypass('hdr', 'HDR video')}
  {#if config.hdr === 'hdr10'}
    <p class="notice">Requires a matching 10-bit SVT-AV1 profile and static 10-bit HDR10 with PQ, BT.2020 and limited range. Other HDR, including HLG, is copied. Dolby Vision has its own rule below.</p>
  {/if}
  {@render bypass('dolbyVision', 'Dolby Vision')}
  <p class="hint">Dolby Vision is never re-encoded, even with HDR10 encoding enabled.</p>
  {@render bypass('unsafeVideo', 'Other unsafe video')}
  {@render toggle('protectLossless', 'Protect lossless sources', false, 'Apply the unsafe video policy to lossless sources. Re-encoded lossless sources are staging only.')}
  <p class="hint">Applies to sources such as interlaced video or video with transparency.</p>
{/snippet}

{#snippet audio()}
  <label>Audio tracks
    <select value={config.audioMode ?? 'all'} onchange={event => config.audioMode = event.currentTarget.value}>
      <option value="all">Keep all audio</option><option value="languages">Select by language</option>
    </select>
  </label>
  {#if config.audioMode === 'languages'}
    {@render languageList('audioLanguages', 'Audio languages', true)}
    {@render toggle('keepNative', 'Also keep native audio', true, 'If the original language is uncertain, keep possible native tracks rather than guessing from the first or default track.')}
    {#if config.keepNative !== 'false'}
      {@render languageList('nativeLanguages', 'Native language override', false)}
    {/if}
    {@render toggle('keepCommentary', 'Keep commentary', true, 'Include recognized commentary even outside the selected languages.')}
    {@render toggle('keepUnknownAudio', 'Keep unknown audio languages', true, 'Include tracks without a reliable language tag.')}
    <p class="notice">If the filter would remove all source audio, the job fails instead of producing a silent file.</p>
  {/if}
{/snippet}

{#snippet stereo()}
  {@render toggle('stereoMix', 'Add stereo mixes', false, 'Keep each selected original. Add a separate stereo track for every non-stereo track, including mono.')}
  {#if config.stereoMix === 'true'}
    <label>Stereo codec
      <select value={config.mixCodec ?? 'aac'} onchange={event => config.mixCodec = event.currentTarget.value}>
        <option value="aac">AAC</option><option value="libopus">Opus · libopus</option>
      </select>
    </label>
    {@render integer('mixBitrate', 'Bitrate per mix (kb/s)', '160', 64, 512)}
    <p class="hint">AAC offers broad playback support. Opus favors compression. Higher bitrates use more space.</p>
  {/if}
{/snippet}

{#snippet subtitles()}
  <label>Subtitle tracks
    <select value={config.subtitleMode ?? 'all'} onchange={event => config.subtitleMode = event.currentTarget.value}>
      <option value="all">Keep all subtitles</option><option value="languages">Select by language</option><option value="none">Remove all subtitles</option>
    </select>
  </label>
  {#if config.subtitleMode === 'languages'}
    {@render languageList('subtitleLanguages', 'Subtitle languages', true)}
    {@render toggle('keepUnknownSubtitles', 'Keep unknown subtitle languages', true, 'Include subtitles without a reliable language tag.')}
    {@render toggle('keepForced', 'Keep forced subtitles', false, 'Keep tracks marked forced even if their language is not selected.')}
  {/if}
  {#if config.subtitleMode !== 'none'}
    <p class="hint">Subtitles stay separate from the video. MP4 requires mov_text; image subtitles can prevent the render.</p>
  {/if}
{/snippet}

{#snippet container()}
  <label>Output container
    <select value={config.container ?? 'mkv'} onchange={event => setContainer(event.currentTarget.value)}>
      <option value="mkv">MKV · Matroska</option><option value="mp4">MP4</option>
    </select>
  </label>
  <p class="hint">{mp4 ? 'MP4 disables attachments and uses mov_text for subtitles.' : 'MKV supports attachments and a wide range of track formats.'} If a selected track cannot be carried, the job fails rather than silently dropping it.</p>
  {@render toggle('attachments', 'Keep attachments', true, mp4 ? 'Unavailable in MP4. Choose MKV to include attached files.' : 'Include attached files such as subtitle fonts.', mp4)}
  {@render toggle('chapters', 'Keep chapters', true, 'Preserve chapter markers for navigation.')}
  {@render toggle('extraVideo', 'Keep additional video', true, 'Copy video streams beyond the primary video without applying encoding profiles to them.')}
{/snippet}

<div class="render stack min-w-0 gap-4">
  {#if processor === 'media.video'}
    {#if draft.profiles}
      <VideoProfiles bind:profiles={draft.profiles} onchange={() => config.videoProfiles = JSON.stringify(draft.profiles)} />
    {:else}
      <div class="error flex-wrap items-center">
        The saved profiles cannot be edited in this version. Reset them to copy the original video.
        <button type="button" class="btn small" onclick={() => { delete config.videoProfiles; draft.profiles = readProfiles() }}>Reset profiles</button>
      </div>
    {/if}
  {:else if processor === 'media.guard'}
    {@render guard()}
  {:else if processor === 'media.size'}
    {@render toggle('smaller', 'Require smaller video', false, 'Compare the primary video’s encoded bytes only, not the total file size. A video of equal size also fails this check.')}
  {:else if processor === 'media.quality'}
    {@render threshold('meanSSIM', 'Minimum mean SSIM')}
    {@render threshold('worstSSIM', 'Minimum worst-frame SSIM')}
    {@render threshold('p01SSIM', 'Minimum 1st-percentile SSIM')}
    {@render threshold('sceneSSIM', 'Minimum worst-scene mean SSIM')}
    <p class="hint">Structural similarity (SSIM) compares every frame with the source. Set each minimum from 0 (off) to 1 (identical). All enabled checks must pass. The 1st percentile measures the bottom 1% of frames. Scene checks use source cuts and report the five lowest scene averages for review. Set separate limits on SDR and HDR routes. Scores don’t guarantee visual quality.</p>
  {:else if processor === 'media.adaptive'}
    {@render toggle('adaptive', 'Retry oversized video', false, 'Increase CRF to reduce size. Higher CRF can lower quality, and each retry encodes the video again.')}
    {#if config.adaptive === 'true'}
      <p class="notice">On this route, enable “Require smaller video” and set at least one SSIM minimum above 0 before muxing.</p>
      {@render integer('crfStep', 'CRF increase per retry', '2', 1, 8)}
      {@render integer('crfMax', 'Maximum retry CRF', '36', 1, 63)}
      {@render integer('crfRetries', 'Retries after the first encode', '2', 1, 5)}
      <p class="hint">Retries start from the matching profile’s CRF and never exceed the encoder limit (51 for H.264/H.265, 63 for AV1). If quality fails, stop immediately and use the fallback.</p>
    {/if}
  {:else if processor === 'media.audio'}
    {@render audio()}
  {:else if processor === 'media.stereo'}
    {@render stereo()}
  {:else if processor === 'media.subtitles'}
    {@render subtitles()}
  {:else if processor === 'media.sample'}
    {@render integer('sampleStart', 'Source start (seconds)', '0', 0, 86400)}
    {@render integer('sampleDuration', 'Sample duration (seconds)', '0', 0, 3600)}
    <p class="hint">Set duration to 0 to process the entire source, ignoring the start time. Otherwise the output is a sample, not a full render. Cuts align to keyframes, so timing is approximate.</p>
  {:else if processor === 'media.fallback'}
    <label>If an encode fails a size or quality check
      <select value={config.fallback ?? 'copy'} onchange={event => config.fallback = event.currentTarget.value}>
        <option value="copy">Copy original video and keep other changes</option><option value="fail">Fail the job</option>
      </select>
    </label>
    <p class="hint">Applies after any adaptive retries. It does not override source rejections.</p>
  {:else if processor === 'media.render'}
    <p class="hint">Combine the media settings on this route into one output from the source. With no settings, keep all tracks and copy the original video and audio.</p>
    {@render container()}
  {/if}
</div>

<style>
  .render :global(input:user-invalid) { border-color: #b42335; }
</style>
