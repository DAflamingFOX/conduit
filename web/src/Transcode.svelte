<script lang="ts">
  let { config = $bindable() }: { config: Record<string, string> } = $props()
  const presets = ['ultrafast', 'superfast', 'veryfast', 'faster', 'fast', 'medium', 'slow', 'slower', 'veryslow']
</script>

<div class="rounded-xl bg-slate-50 p-4">
  <div class="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
    <label>Video codec
      <select bind:value={config.codec}>
        <option value="libx264">H.264 · libx264</option>
        <option value="libx265">H.265 · libx265</option>
      </select>
    </label>
    <label>Quality (CRF)
      <input type="number" min="0" max="51" step="1" required value={config.crf} oninput={event => config.crf = event.currentTarget.value} />
    </label>
    <label>Encoder preset
      <select bind:value={config.preset}>
        {#each presets as preset}<option value={preset}>{preset}</option>{/each}
      </select>
    </label>
    <label>Container
      <select bind:value={config.container}><option value="mp4">MP4</option><option value="mkv">MKV</option></select>
    </label>
  </div>
  <p class="hint mt-3">CRF ranges from 0 to 51. Lower values favor quality. Slower presets trade processing time for compression.</p>
</div>
