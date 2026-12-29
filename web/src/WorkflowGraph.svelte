<script lang="ts" module>
  import {
    AudioLines, Captions, ClipboardCopy, FileArchive, Film, Gauge, GitBranch, Image, Package,
    Scale, Scissors, ShieldCheck, SlidersHorizontal, Split, Video, Volume2, Workflow,
  } from '@lucide/svelte'
  import { isProcessor } from './format'
  import type { Processor } from './types'

  const icons = {
    'flow.branch': GitBranch, 'file.copy': ClipboardCopy, 'file.gzip': FileArchive, 'media.thumbnail': Image,
    'media.transcode': Film, 'media.video': Video, 'media.guard': ShieldCheck, 'media.size': Scale,
    'media.quality': Gauge, 'media.adaptive': SlidersHorizontal, 'media.fallback': Split,
    'media.audio': AudioLines, 'media.stereo': Volume2, 'media.subtitles': Captions, 'media.sample': Scissors,
    'media.render': Package,
  } satisfies Record<Processor, typeof Film>

  export function nodeIcon(processor: string) {
    return isProcessor(processor) ? icons[processor] : Workflow
  }
</script>

<script lang="ts">
  import { onMount } from 'svelte'
  import { ArrowDownToLine, CirclePlus, CornerDownLeft, FileInput, Filter, GitMerge, Plus } from '@lucide/svelte'
  import { processorName } from './format'
  import { isFile, maxNodes, summary, type Node, type Position, type Slot } from './workflow'

  let { steps, rows, selected, ruleCount, moving, select, insert, template }: {
    steps: Node[]; rows: Position[]; selected: number; ruleCount: number; moving: boolean
    select: (key: number) => void; insert: (slot: Slot) => void; template: () => void
  } = $props()

  let canvas: HTMLDivElement
  const labels = $derived(new Map(rows.map(({ node }) => [node.key, node.id])))

  // Center inside the scrolling canvas only, without moving the page or inspector.
  export function reveal(key: number) {
    const target = canvas.querySelector<HTMLElement>(`[data-node="${key}"]`)
    if (!target) return
    const box = target.getBoundingClientRect()
    const frame = canvas.getBoundingClientRect()
    canvas.scrollBy(box.left - frame.left + (box.width - canvas.clientWidth) / 2,
      box.top - frame.top + (box.height - canvas.clientHeight) / 2)
  }
  onMount(() => reveal(selected))
</script>

{#snippet connection(lane: Node[], index: number, depth: number, route: string)}
  {const end = $derived(index === lane.length)}
  {const position = $derived(end ? `at end of ${route}` : `before ${lane[index].id}`)}
  <div class={['wire', { last: end && !depth }]}>
    <button type="button" class={['port', { moving }]} disabled={!moving && rows.length >= maxNodes}
      aria-label="{moving ? 'Move here' : 'Add node'} {position}" title="{moving ? 'Move here' : 'Add node'} {position}"
      onclick={() => insert({ lane, index, depth })}>
      {#if moving}<CornerDownLeft size={16} />{:else}<Plus size={16} />{/if}
      {#if end && (!depth || !lane.length)}{moving ? 'Move here' : 'Add node'}{/if}
    </button>
  </div>
{/snippet}

{#snippet sequence(lane: Node[], depth: number, route: string)}
  {#each lane as node, i (node.key)}
    {const branch = $derived(node.processor === 'flow.branch')}
    {const file = $derived(isFile(node.processor))}
    {const Icon = $derived(nodeIcon(node.processor))}
    {const detail = $derived(summary(node))}
    {@render connection(lane, i, depth, route)}
    <button type="button" class={['card', { branch, file }]} data-node={node.key} aria-pressed={selected === node.key}
      title="{node.id} · {processorName(node.processor)}{detail && ` · ${detail}`}" onclick={() => select(node.key)}>
      <span class="row justify-between gap-1">
        <span class="row min-w-0 gap-2"><Icon size={16} /><strong>{processorName(node.processor)}</strong></span>
        {#if node.publish}<span title="Published output" class="publish"><ArrowDownToLine size={14} /><span class="sr-only">Published</span></span>{/if}
      </span>
      {#if detail}<span class="block truncate text-[12px] text-slate-600">{detail}</span>{/if}
      <span class="row gap-1.5 text-[11px] text-muted">
        <span class="truncate">{node.id || 'Missing ID'}</span>
        {#if file}
          <span class="truncate">← {node.input ? labels.get(node.input) || 'Missing input' : 'source'}</span>
          {#if node.when.length}<Filter size={12} />{node.when.length}{/if}
        {/if}
      </span>
    </button>
    {#if branch}
      <div class="stem"></div>
      <div class="fork">
        {#each ['Yes', 'No'] as answer, arm}
          <div class="lane">
            <span class={['answer', { no: arm === 1 }]}>{answer}</span>
            {@render sequence(arm ? node.else : node.then, depth + 1, `${node.id} · ${answer}`)}
            <div class="stem grow"></div>
          </div>
        {/each}
      </div>
      <div class="stem"></div>
      <span class="row gap-1.5 rounded-full border border-slate-300 bg-white px-3 py-1 text-xs font-semibold text-slate-600">
        <GitMerge size={14} /> Rejoin
      </span>
    {/if}
  {/each}
  {@render connection(lane, lane.length, depth, route)}
{/snippet}

<div class="canvas" bind:this={canvas} role="region" aria-label="Workflow graph">
  <div class="diagram">
    <button type="button" class="card source" data-node="0" aria-pressed={selected === 0} onclick={() => select(0)}>
      <span class="row gap-2"><FileInput size={16} /><strong>Source file</strong></span>
      <span class="text-xs text-muted">{ruleCount ? `${ruleCount} matching rule${ruleCount === 1 ? '' : 's'}` : 'All files · Edit matching rules'}</span>
    </button>
    {@render sequence(steps, 0, 'workflow')}
    {#if !steps.length}
      <div class="starter">
        <Film class="mx-auto text-accent" size={24} />
        <h3 class="mt-2">Build a media workflow</h3>
        <p class="hint my-2">Start with editable video, audio, subtitle and safety settings. Copy tracks to MKV by default.</p>
        <button class="btn primary mt-1" type="button" onclick={template}><CirclePlus />Add media chain</button>
      </div>
    {/if}
  </div>
</div>

<style>
  .canvas {
    --line: #9aaec0;
    --card: 220px;
    position: relative;
    overflow: auto;
    background: radial-gradient(#ccd8e4 0.8px, transparent 1px) 0 0 / 16px 16px #f5f8fb;
    height: clamp(450px, 69dvh, 850px);
    border-radius: 0 0 13px 13px;
    scrollbar-color: #b7c6d5 transparent;
  }
  .diagram, .lane { display: flex; flex-direction: column; align-items: center; }
  .diagram { width: max-content; min-width: 100%; padding: 24px 12px; }
  .card, .starter {
    width: var(--card);
    background: white;
    border-radius: 12px;
    box-shadow: 0 2px 5px #172f4f0c;
    border: 1px solid #c5d2de;
    padding: 11px 13px;
  }
  .starter { margin-top: 1rem; text-align: center; width: min(265px, var(--card)); border-style: dashed; }
  .card { --tone: #475569; display: grid; grid-template-columns: minmax(0, 1fr); gap: 4px; text-align: left; font-size: 13px; }
  .card > span:first-child { color: var(--tone); }
  .card.file { --tone: #075985; }
  .card.source { --tone: var(--color-accent); }
  .card.branch { --tone: #6944a6; background: #fcfaff; border-color: #ccb9e9; }
  .card:hover { border-color: var(--tone); }
  .card[aria-pressed=true] { border-color: var(--color-accent); box-shadow: 0 0 0 3px #09978532, 0 2px 5px #172f4f12; }
  .publish { border-radius: 5px; color: var(--color-accent); background: #e6f7f3; padding: 3px; }
  .wire { display: grid; place-items: center; position: relative; height: 54px; }
  .wire::before, .stem { width: 2px; background: var(--line); }
  .wire::before { content: ''; position: absolute; inset-block: 0; }
  .wire:not(.last)::after {
    content: ''; position: absolute; bottom: 0; border: 5px solid transparent; border-bottom: none; border-top: 6px solid var(--line);
  }
  .wire.last::before { bottom: 50%; }
  .wire.last { align-items: end; }
  .port {
    position: relative; min-width: 28px; height: 28px; display: flex; align-items: center; justify-content: center; gap: 4px; padding-inline: 6px;
    border: 1px solid #a7bbc9; color: #426078; border-radius: 30px; background: white; font-size: 12px; font-weight: 600;
  }
  .port:hover:not(:disabled), .port.moving { color: white; border-color: var(--color-accent); background: var(--color-accent); }
  .stem { min-height: 18px; }
  .fork { display: flex; }
  .lane { position: relative; min-width: calc(var(--card) + 26px); padding-block: 16px; }
  .lane::before, .lane::after {
    content: ''; position: absolute; width: calc(50% + 1px); height: 17px; right: 0;
    border: solid var(--line); border-width: 2px 0 0 2px; border-top-left-radius: 10px;
  }
  .lane::before { top: 0; }
  .lane::after { bottom: 0; transform: scaleY(-1); }
  .lane:last-child::before, .lane:last-child::after { left: 0; right: auto; scale: -1 1; }
  .answer { padding: 3px 14px; border-radius: 30px; font-size: 12px; font-weight: 650; color: #04655e; background: #d2f6e9; border: 1px solid #89d4bd; }
  .answer.no { color: #985113; background: #fff2d9; border-color: #f5ce8e; }
  @media (max-width: 767px) {
    .canvas { --card: 206px; height: clamp(360px, 57dvh, 550px); }
    .port { height: 34px; min-width: 34px; }
  }
</style>
