<script lang="ts">
  import { ArrowDown, ArrowUp, Plus, Trash2 } from '@lucide/svelte'
  import { codecs, maxProfiles, type VideoProfile } from './render'

  let { profiles = $bindable(), onchange }: {
    profiles: VideoProfile[]
    onchange: () => void
  } = $props()

  const presets = ['ultrafast', 'superfast', 'veryfast', 'faster', 'fast', 'medium', 'slow', 'slower', 'veryslow', 'placebo']
  const svtPresets = Array.from({ length: 13 }, (_, i) => String(i))
  type NumericKey = 'value' | 'crf' | 'gop' | 'grain' | 'lookahead' | 'parallelism'

  function update(row: VideoProfile, changes: Partial<VideoProfile>) {
    Object.assign(row, changes)
    onchange()
  }

  function changeCodec(index: number, codec: VideoProfile['codec']) {
    const { field, op, value, preset, crf, depth, gop } = profiles[index]
    // Keep the match, but never send another encoder's options.
    const next: VideoProfile = field === 'always' ? { field, codec } : { field, op, value, codec }
    if (codec === 'libsvtav1') {
      Object.assign(next, { preset: '8', crf: 35, depth: depth ?? 8, gop: gop ?? 0, tune: 0, grain: 0, lookahead: -1, parallelism: 0 })
    } else if (codec !== 'copy') {
      const sameFamily = preset && presets.includes(preset)
      Object.assign(next, { preset: sameFamily ? preset : 'medium', crf: sameFamily ? crf : codec === 'libx264' ? 23 : 28,
        depth: depth ?? 8, gop: gop ?? 0 })
    }
    profiles[index] = next
    onchange()
  }

  function add() {
    profiles.splice(profiles.length - 1, 0, { field: 'height', op: 'gte', codec: 'copy' })
    onchange()
  }

  function move(index: number, offset: number) {
    const [row] = profiles.splice(index, 1)
    profiles.splice(index + offset, 0, row)
    onchange()
  }
</script>

{#snippet numberField(row: VideoProfile, key: NumericKey, title: string, min: number, max: number, hint: string)}
  <label>{title}
    <input type="number" {min} {max} step="1" required value={row[key]}
      oninput={event => update(row, { [key]: event.currentTarget.value === '' ? undefined : event.currentTarget.valueAsNumber })} />
    <span class="hint">{hint}</span>
  </label>
{/snippet}

<div>
  <h3>Video profiles</h3>
  <p class="hint mt-1">The first matching rule wins. Compare source dimensions in pixels without resizing. Set the fallback to apply one action to all other videos.</p>
</div>
{#each profiles as row, i (row)}
  {const fallback = $derived(row.field === 'always')}
  {const svt = $derived(row.codec === 'libsvtav1')}
  {#if fallback}
    <div class="row flex-wrap justify-between">
      <button type="button" class="btn small" disabled={profiles.length >= maxProfiles} onclick={add}><Plus />Add profile</button>
      <span class="hint">{profiles.length} of {maxProfiles} profiles including fallback</span>
    </div>
  {/if}
  <fieldset class="@container stack min-w-0 gap-3 rounded-xl border border-line bg-white p-3" aria-label={fallback ? 'Fallback profile' : `Video profile ${i + 1}`}>
    <div class="row flex-wrap justify-between">
      {#if fallback}
        <h3>Fallback · always matches</h3>
      {:else}
        <h3>Profile {i + 1}</h3>
        <div class="flex gap-1">
          <button type="button" class="icon-btn" aria-label="Move profile {i + 1} up" title="Move up" disabled={i === 0} onclick={() => move(i, -1)}><ArrowUp /></button>
          <button type="button" class="icon-btn" aria-label="Move profile {i + 1} down" title="Move down" disabled={i === profiles.length - 2} onclick={() => move(i, 1)}><ArrowDown /></button>
          <button type="button" class="icon-btn danger" aria-label="Remove profile {i + 1}" title="Remove profile" onclick={() => { profiles.splice(i, 1); onchange() }}><Trash2 /></button>
        </div>
      {/if}
    </div>
    <div class="grid items-start gap-3 @sm:grid-cols-2">
      {#if !fallback}
        <label>Dimension
          <select value={row.field} onchange={event => update(row, { field: event.currentTarget.value as VideoProfile['field'] })}>
            <option value="height">Height</option><option value="width">Width</option>
          </select>
        </label>
        <label>Comparison
          <select value={row.op} onchange={event => update(row, { op: event.currentTarget.value as VideoProfile['op'] })}>
            <option value="gte">At least (≥)</option><option value="lte">At most (≤)</option><option value="eq">Exactly (=)</option>
          </select>
        </label>
        {@render numberField(row, 'value', 'Threshold (px)', 1, 65535, '1–65,535 pixels')}
      {/if}
      <label class={fallback ? '@sm:col-span-2' : ''}>Video codec
        <select value={row.codec} onchange={event => changeCodec(i, event.currentTarget.value as VideoProfile['codec'])}>
          {#each Object.entries(codecs) as [codec, name]}
            <option value={codec}>{codec === 'copy' ? 'Copy without encoding' : `${name} · ${codec}`}</option>
          {/each}
        </select>
      </label>
    </div>
    {#if row.codec !== 'copy'}
      <div class="grid items-start gap-3 border-t border-line pt-3 @sm:grid-cols-2">
        <label>Encoder preset
          <select required value={row.preset} onchange={event => update(row, { preset: event.currentTarget.value })}>
            {#each svt ? svtPresets : presets as preset}<option value={preset}>{preset}</option>{/each}
          </select>
          <span class="hint">{svt ? '0 is slowest, 12 fastest.' : 'Slower presets favor compression.'}</span>
        </label>
        {@render numberField(row, 'crf', 'Quality (CRF)', 0, svt ? 63 : 51, `0–${svt ? 63 : 51}. Lower favors quality.`)}
        {@render numberField(row, 'gop', 'Keyframe interval (GOP)', 0, 10000, '0 for auto or 1–10,000 frames.')}
        <label>Bit depth
          <select value={String(row.depth)} onchange={event => update(row, { depth: Number(event.currentTarget.value) })}>
            <option value="8">8-bit</option><option value="10">10-bit</option>
          </select>
          <span class="hint">{svt ? 'HDR10 encoding requires 10-bit and a guard that enables HDR10.' : '10-bit needs compatible playback.'}</span>
        </label>
        {#if svt}
          <label>SVT tune
            <select value={String(row.tune)} onchange={event => update(row, { tune: Number(event.currentTarget.value) })}>
              <option value="0">0 · Visual quality</option><option value="1">1 · PSNR</option><option value="2">2 · SSIM</option>
            </select>
            <span class="hint">Choose a visual or measured quality target.</span>
          </label>
          {@render numberField(row, 'grain', 'Film grain', 0, 50, '0 disables synthesis. Increase up to 50 for stronger grain modeling.')}
          {@render numberField(row, 'lookahead', 'Lookahead', -1, 120, '−1 for auto or 0–120 future frames to analyze.')}
          {@render numberField(row, 'parallelism', 'Parallelism', 0, 6, '0 for auto. Higher levels (1–6) can use more memory.')}
        {/if}
      </div>
    {/if}
  </fieldset>
{/each}
