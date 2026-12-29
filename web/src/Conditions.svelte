<script lang="ts">
  import { Plus, X } from '@lucide/svelte'
  import type { Condition } from './types'

  let { rules = $bindable(), step = false }: { rules: Condition[]; step?: boolean } = $props()
  const fields: Record<string, string> = {
    'file.ext': 'File extension', 'file.name': 'File name', 'file.size': 'File size (bytes)',
    'media.videoCodec': 'Video codec', 'media.audioCodec': 'Audio codec',
    'media.width': 'Width (px)', 'media.height': 'Height (px)',
    'media.dynamicRange': 'Dynamic range', 'media.videoBitrate': 'Video bitrate (bits/s)',
    'media.duration': 'Duration (seconds)', 'media.format': 'Media format', 'media.error': 'Media probe error',
  }
  const operators = {
    eq: 'Equals', ne: 'Does not equal', contains: 'Contains', exists: 'Exists',
    gt: 'Greater than', gte: 'At least (≥)', lt: 'Less than', lte: 'At most (≤)',
  }
  const label = $derived(step ? 'condition' : 'rule')
</script>

<div class="@container grid min-w-0 gap-2.5">
  {#each rules as rule, index (rule)}
    {const known = $derived(Object.hasOwn(fields, rule.field))}
    {const prefix = $derived(`${step ? 'Condition' : 'Rule'} ${index + 1}`)}
    <div class="grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-start gap-1.5">
      <div class="grid min-w-0 gap-2 @sm:grid-cols-2 @2xl:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)_minmax(0,1fr)]">
        <div class="grid min-w-0 gap-2">
          <select aria-label="{prefix} field" value={known ? rule.field : ''} onchange={event => rule.field = event.currentTarget.value}>
            {#each Object.entries(fields) as [key, title]}<option value={key}>{title}</option>{/each}
            <option value="">Custom field…</option>
          </select>
          {#if !known}
            <input aria-label="{prefix} custom field" required maxlength="128" placeholder="namespace.field" pattern=".+\..+" bind:value={rule.field} />
          {/if}
        </div>
        <select aria-label="{prefix} operator" bind:value={rule.op}>
          {#each Object.entries(operators) as [key, title]}<option value={key}>{title}</option>{/each}
        </select>
        {#if ['lt', 'gt', 'lte', 'gte'].includes(rule.op)}
          <input type="number" step="any" required aria-label="{prefix} value" placeholder="Number" value={rule.value} oninput={event => rule.value = event.currentTarget.value} />
        {:else if rule.op !== 'exists'}
          {#if rule.field === 'media.dynamicRange'}
            <label class="@sm:col-span-2 @2xl:col-span-1">
              <input aria-label="{prefix} value" placeholder="e.g. HDR10" list="dynamic-ranges" bind:value={rule.value} />
              <span class="hint">SDR, HDR10, Dolby Vision, HLG or HDR</span>
            </label>
          {:else}
            <input aria-label="{prefix} value" placeholder={rule.field === 'file.ext' ? '.mp4' : 'Value'} bind:value={rule.value} />
          {/if}
        {/if}
      </div>
      <button type="button" class="icon-btn danger mt-0.5" aria-label="Remove {label} {index + 1}" title="Remove {label}" onclick={() => rules.splice(index, 1)}><X /></button>
    </div>
  {/each}
  <button class="link justify-self-start py-1" type="button" onclick={() => rules.push({ field: 'file.ext', op: 'eq', value: '' })}><Plus size={16} /> Add {label}</button>
</div>
