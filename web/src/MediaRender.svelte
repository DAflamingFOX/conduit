<script lang="ts">
  import { untrack, type Snippet } from 'svelte'
  import { AudioLines, Captions, ChevronDown, Film, Package } from '@lucide/svelte'
  import { audioSummary, readProfiles, subtitleSummary, videoSummary } from './render'
  import VideoProfiles from './VideoProfiles.svelte'

  let { config = $bindable() }: { config: Record<string, string> } = $props()
  let profiles = $state(untrack(() => readProfiles(config.videoProfiles)))
  const mp4 = $derived(config.container === 'mp4')
  let mkvAttachments: string | undefined
  const extras = $derived([
    !mp4 && config.attachments !== 'false' && 'attachments',
    config.chapters !== 'false' && 'chapters',
    config.extraVideo !== 'false' && 'extra video',
  ].filter(Boolean).join(', '))
  const language = String.raw`[A-Za-z]{2,3}(?:(?:-|_)[A-Za-z]{4})?(?:(?:-|_)(?:[A-Za-z]{2}|[0-9]{3}))?`
  const languages = `\\s*${language}\\s*(?:,\\s*${language}\\s*)*`
  const codecNames = String.raw`\s*[A-Za-z0-9_]{1,64}\s*(?:,\s*[A-Za-z0-9_]{1,64}\s*)*`

  function setContainer(value: string) {
    if (value === 'mp4') {
      mkvAttachments = config.attachments
      config.attachments = 'false'
    } else if (mkvAttachments === undefined) {
      delete config.attachments
    } else {
      config.attachments = mkvAttachments
    }
    config.container = value
  }

  // A temporarily invalid value must not prevent saving after its mode is
  // switched off. Keep it visible when that control is opened again.
  let unfinished = $state<Record<string, string>>({})
  function editInput(key: string, input: HTMLInputElement) {
    if (!input.validity.valid) {
      unfinished[key] = input.value
      delete config[key]
      return
    }
    delete unfinished[key]
    if (!input.value) delete config[key]
    else config[key] = input.type === 'number' ? String(input.valueAsNumber) : input.value
  }
</script>

{#snippet section(Icon: typeof Film, title: string, summary: string, body: Snippet)}
  <details class="group min-w-0 rounded-xl border border-line" oninvalidcapture={event => event.currentTarget.open = true}>
    <summary class="row list-none rounded-xl p-3 hover:bg-slate-50 sm:gap-4 sm:px-4">
      <span class="tile size-8 rounded-lg"><Icon size={17} /></span>
      <span class="grid min-w-0 flex-1 items-center gap-x-3 sm:grid-cols-[7rem_minmax(0,1fr)]">
        <strong>{title}</strong><span class="hint break-path">{summary}</span>
      </span>
      <ChevronDown size={17} class="text-muted group-open:rotate-180" />
    </summary>
    <div class="stack gap-4 rounded-b-xl border-t border-line bg-slate-50 p-3 sm:p-4">{@render body()}</div>
  </details>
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
      value={unfinished[key] ?? config[key] ?? ''} oninput={event => editInput(key, event.currentTarget)} />
    <span class="hint">{required ? 'Enter at least one' : 'Optional'} ISO language code. Separate with commas, e.g. en, fra, pt-BR. {required ? 'Use the unknown-language option for untagged tracks.' : 'Leave empty to use evidence from the source.'}</span>
  </label>
{/snippet}

{#snippet bypass(key: string, title: string)}
  <label>{title}
    <select value={config[key] ?? 'copy'} onchange={event => config[key] = event.currentTarget.value}>
      <option value="copy">Copy original video</option><option value="reject">Reject file</option>
    </select>
  </label>
{/snippet}

{#snippet threshold(key: string, title: string)}
  <label>{title}
    <input type="number" min="0" max="1" step="any" required value={config[key] ?? '0'}
      oninput={event => config[key] = event.currentTarget.value} />
  </label>
{/snippet}

{#snippet video()}
  {#if profiles}
    <VideoProfiles bind:profiles onchange={() => config.videoProfiles = JSON.stringify(profiles)} />
  {:else}
    <div class="error flex-wrap items-center">
      The saved profiles cannot be edited in this version. Reset them to copy the original video.
      <button type="button" class="btn small" onclick={() => { delete config.videoProfiles; profiles = readProfiles() }}>Reset profiles</button>
    </div>
  {/if}
  <div class="stack gap-3 border-t border-line pt-4">
    <div>
      <h3>Before encoding</h3>
      <p class="hint mt-1">Bypass encoding for selected codecs. For HDR or unsafe sources such as interlaced video or video with transparency, copy the original video or stop the job.</p>
    </div>
    <label>Codecs to copy instead
      <input value={unfinished.skipCodecs ?? config.skipCodecs ?? ''} placeholder="Leave empty for no exclusions" spellcheck="false" pattern={codecNames}
        title="Comma-separated FFprobe codec names (letters, digits or underscores, up to 64 characters each)"
        oninput={event => editInput('skipCodecs', event.currentTarget)} />
      <span class="hint">Use comma-separated FFprobe codec names such as h264 or hevc, not encoder names.</span>
    </label>
    <div class="grid gap-3 sm:grid-cols-2">
      {@render bypass('hdr', 'HDR video')}
      {@render bypass('unsafeVideo', 'Other unsafe video')}
    </div>
  </div>
  <div class="stack gap-3 border-t border-line pt-4">
    <h3>After encoding</h3>
    {@render toggle('smaller', 'Require smaller video', false, 'Compare the primary video’s encoded bytes only, not the total file size.')}
    <div>
      <div class="grid gap-3 sm:grid-cols-2">
        {@render threshold('meanSSIM', 'Minimum mean SSIM')}
        {@render threshold('worstSSIM', 'Minimum worst-frame SSIM')}
      </div>
      <p class="hint mt-2">Structural similarity (SSIM) compares every frame with the source and adds processing time. Set each minimum independently from 0 (off) to 1 (identical). The mean covers the whole video; the worst frame is the lowest score.</p>
    </div>
    <label>If an encode misses a threshold
      <select value={config.fallback ?? 'copy'} onchange={event => config.fallback = event.currentTarget.value}>
        <option value="copy">Copy original video and keep other changes</option><option value="fail">Fail the job</option>
      </select>
    </label>
  </div>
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
  <div class="stack gap-3 border-t border-line pt-4">
    {@render toggle('stereoMix', 'Add stereo mixes', false, 'Keep each selected original. Add a separate stereo track for every non-stereo track, including mono.')}
    {#if config.stereoMix === 'true'}
      <div class="grid gap-3 sm:grid-cols-2">
        <label>Stereo codec
          <select value={config.mixCodec ?? 'aac'} onchange={event => config.mixCodec = event.currentTarget.value}>
            <option value="aac">AAC</option><option value="libopus">Opus · libopus</option>
          </select>
        </label>
        <label>Bitrate per mix (kb/s)
          <input type="number" min="64" max="512" step="1" required value={unfinished.mixBitrate ?? config.mixBitrate ?? '160'}
            oninput={event => editInput('mixBitrate', event.currentTarget)} />
        </label>
      </div>
      <p class="hint">AAC offers broad playback support. Opus favors compression. Choose 64–512 kb/s; higher bitrates use more space.</p>
    {/if}
  </div>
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
    <p class="hint">{mp4 ? 'MP4 uses mov_text subtitles. Incompatible tracks such as image subtitles can prevent the render.' : 'Keep subtitles as separate tracks, without burning them into the video.'}</p>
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

<div class="render stack gap-2">
  <p class="hint mb-1">Media render uses the source file only and combines these choices into one output. By default it keeps all tracks and copies the original video and audio. Published results stay in staging and cannot replace the source.</p>
  {@render section(Film, 'Video', videoSummary(profiles), video)}
  {@render section(AudioLines, 'Audio', audioSummary(config), audio)}
  {@render section(Captions, 'Subtitles', subtitleSummary(config), subtitles)}
  {@render section(Package, 'Container', `${mp4 ? 'MP4' : 'MKV'} · ${extras || 'No extras'}`, container)}
</div>

<style>
  .render :global(input:user-invalid) { border-color: #b42335; }
</style>
