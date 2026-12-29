<script lang="ts">
  import { tick, untrack } from 'svelte'
  import {
    ArrowDown, ArrowLeft, ArrowLeftRight, ArrowUp, FileInput, Film, GitBranch, Info, LocateFixed,
    Move, Plus, Save, Trash2, Workflow as WorkflowIcon,
  } from '@lucide/svelte'
  import { action, api, app } from './api.svelte'
  import { isProcessor, processorName } from './format'
  import { readProfiles } from './render'
  import type { Condition, Processor, Snapshot, Workflow } from './types'
  import {
    changeFileProcessor, conditions, Draft, fileProcessors, inputs, isFile, maxDepth, maxNodes, mediaChain,
    moveNode, positions, serialize, settings, type Node, type Position, type Slot,
  } from './workflow'
  import Conditions from './Conditions.svelte'
  import Dialog from './Dialog.svelte'
  import Transcode from './Transcode.svelte'
  import MediaRender from './MediaRender.svelte'
  import WorkflowGraph, { nodeIcon } from './WorkflowGraph.svelte'

  let { data, section }: { data: Snapshot; section: string } = $props()
  // Refreshes never rebase a private draft onto a newer workflow version.
  const original = untrack(() => data.workflows.find(w => w.id === Number(section)))
  const draft = new Draft()
  let steps = $state(draft.open(original?.steps ?? []))
  let name = $state(original?.name ?? '')
  let libraryId = $state(original?.libraryId ?? 0)
  let automatic = $state(original?.automatic ?? false)
  let rules = $state<Condition[]>(structuredClone(original?.rules ?? []))
  let selected = $state(0)
  let moving = $state(false)
  let removing = $state(false)
  let target = $state.raw<Slot>()
  let error = $state('')
  let graph = $state<WorkflowGraph>()!
  let graphPanel = $state<HTMLElement>()!
  let inspector = $state<HTMLElement>()!
  let nameField = $state<HTMLInputElement>()!

  const rows = $derived(positions(steps))
  const current = $derived(rows.find(p => p.node.key === selected))
  const title = $derived(current ? processorName(current.node.processor) : 'Source file')
  const Icon = $derived(current ? nodeIcon(current.node.processor) : FileInput)
  const published = $derived(rows.filter(p => p.node.publish).length)
  const hasMedia = $derived(rows.some(p => p.node.processor.startsWith('media.')))
  const videoRule = $derived(rules.some(rule => rule.field === 'media.videoCodec'))
  const inUse = $derived(selected && rows.some(p => p.node.input === selected))
  const busy = $derived(app.pending.has('workflow'))
  const stale = $derived(original && original.version !== data.workflows.find(w => w.id === original.id)?.version)
  const full = $derived(rows.length >= maxNodes)

  function addVideoRule() {
    rules.push({ field: 'media.videoCodec', op: 'exists', value: '' })
  }

  async function select(key: number, showInspector = true) {
    selected = key
    moving = false
    if (current) current.node.opened = true
    await tick()
    graph.reveal(key)
    inspector.scrollTop = 0
    if (showInspector && inspector.getBoundingClientRect().top > graphPanel.getBoundingClientRect().bottom - 1) {
      inspector.scrollIntoView({ block: 'start' })
    }
  }

  function showGraph() {
    graphPanel.scrollIntoView({ block: 'start' })
    graph.reveal(selected)
  }

  function insert(slot: Slot) {
    error = ''
    if (moving && current) {
      move(current, slot)
    } else {
      target = slot
    }
  }

  function add(processors: Processor[], slot = target!) {
    target = undefined
    const ids = new Set(rows.map(p => p.node.id))
    const nodes = processors.map(processor => draft.create(processor, ids))
    if (!original && !steps.length && !rules.length && processors.some(p => p.startsWith('media.'))) addVideoRule()
    slot.lane.splice(slot.index, 0, ...nodes)
    select(nodes[0].key)
  }

  function move(from: Position, to: Slot) {
    error = moveNode(steps, from, to)
    if (!error) select(from.node.key, false)
  }

  function remove(pos: Position) {
    const { lane, index, parent, node } = pos
    if (!removing && (node.then.length || node.else.length)) {
      removing = true
      return
    }
    removing = false
    error = ''
    lane.splice(index, 1)
    select(lane[index]?.key ?? lane[index - 1]?.key ?? parent?.node.key ?? 0, false)
  }

  function issue(message: string, node?: Node) {
    error = message
    if (node) select(node.key)
    else graphPanel.scrollIntoView({ block: 'start' })
  }

  async function save(event: SubmitEvent) {
    event.preventDefault()
    if (busy || stale) return
    error = ''
    moving = false
    if (!name.trim() || new TextEncoder().encode(name.trim()).length > 100) {
      error = 'Enter a workflow name of 1–100 bytes.'
      nameField.focus()
      return
    }
    // Hidden inspectors retain unfinished edits. Reveal the first invalid control
    // before asking the browser to explain it, even on an unselected branch.
    const invalid = (event.currentTarget as HTMLFormElement).querySelector<HTMLInputElement | HTMLSelectElement>('input:invalid, select:invalid')
    if (invalid) {
      const key = invalid.closest<HTMLElement>('[data-inspector]')?.dataset.inspector
      if (key !== undefined) await select(Number(key))
      error = `Check the highlighted field${key !== undefined ? ` in ${current?.node.id || 'Source file'}` : ''}.`
      invalid.reportValidity()
      return
    }
    if (!published) return issue('Publish at least one output. Add a file or mux node, then enable Publish output.')
    if (rows.length > maxNodes) return issue(`Remove nodes to bring this workflow within the ${maxNodes}-node limit.`)
    const ids = new Set(['source'])
    for (const pos of rows) {
      const node = pos.node
      if (ids.has(node.id)) return issue('Each node needs a unique ID. “source” is reserved.', node)
      ids.add(node.id)
      if (!isProcessor(node.processor)) return issue('Replace the unavailable processor or delete this node.', node)
      if (node.processor === 'flow.branch' && !node.when.length) return issue('A branch requires at least one condition.', node)
      if (node.processor === 'media.video' && !readProfiles(node.config.videoProfiles)) return issue('Reset the unreadable video profiles before saving.', node)
      if (node.input && !inputs(pos).some(n => n.key === node.input)) return issue('Select the source or an earlier result on this route.', node)
    }
    const workflow = {
      ...(original && { id: original.id, version: original.version }),
      name: name.trim(), libraryId, automatic, rules: conditions(rules), steps: serialize(steps, rows),
    }
    const ok = await action('workflow', () => api<Workflow>('/workflows', workflow),
      original ? 'New workflow version saved.' : 'Workflow created.',
      text => issue(text, rows.find(p => text.startsWith(`${p.node.id}:`))?.node))
    if (ok) location.hash = 'workflows'
  }
</script>

{#snippet choice(processor: Processor, disabled = false)}
  {const Choice = $derived(nodeIcon(processor))}
  <button class="btn justify-start text-left" type="button" {disabled} onclick={() => add([processor])}>
    <Choice class="text-accent" />{processorName(processor)}
  </button>
{/snippet}

<a href="#workflows" class="link mb-4"><ArrowLeft size={15} />Workflows</a>
{#if section !== 'new' && !original}
  <p class="error">This workflow is not available. It may have been archived.</p>
{:else}
  <form onsubmit={save} oninput={() => error = ''} novalidate>
    <datalist id="dynamic-ranges">
      {#each ['SDR', 'HDR10', 'Dolby Vision', 'HLG', 'HDR'] as range}<option value={range}></option>{/each}
    </datalist>
    <fieldset class="stack min-w-0" disabled={busy}>
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1>{original ? 'Edit workflow' : 'New workflow'}</h1>
          <p class="hint mt-1">{original ? `Editing v${original.version}. Saving creates a new version without changing existing jobs.` : 'Connect nodes to process a file. Select Source file to set matching rules.'}</p>
        </div>
        <div class="actions">
          <a href="#workflows" class="btn">Cancel</a>
          <button type="submit" class="btn primary" disabled={stale}><Save />{busy ? 'Saving…' : original ? 'Save new version' : 'Create workflow'}</button>
        </div>
      </div>
      <section class="panel grid min-w-0 items-center gap-4 p-4 sm:grid-cols-2 xl:grid-cols-[1fr_1fr_auto]">
        <label>Workflow name<input required maxlength="100" placeholder="Archive originals" bind:this={nameField} bind:value={name} /></label>
        <label>Library
          <select bind:value={libraryId}>
            <option value={0}>All libraries</option>
            {#if libraryId && !data.libraries.some(l => l.id === libraryId)}<option value={libraryId} disabled>Removed library</option>{/if}
            {#each data.libraries as library}<option value={library.id}>{library.name}</option>{/each}
          </select>
        </label>
        <div class="sm:col-span-2 xl:col-span-1">
          <label class="check"><input type="checkbox" bind:checked={automatic} />Run automatically on scan</label>
          <p class="hint mt-1 ml-6">{automatic ? 'Queue matching revisions on scan.' : 'Run manually from Libraries.'}</p>
        </div>
      </section>
      {#if draft.expanded}
        <p class="notice"><Info size={17} />Your render settings are now separate nodes. The saved version stays unchanged until you save a new one.</p>
      {/if}
      {#if stale}<p class="error" role="alert">This workflow has changed or been archived. Reopen it from Workflows to edit the latest version.</p>{/if}
      <div class="workspace">
        <section class="panel graph" bind:this={graphPanel}>
          <div class="stack gap-2 border-b border-line p-3.5">
            <div class="row flex-wrap justify-between gap-2">
              <h2 class="row gap-2"><WorkflowIcon size={17} />Graph</h2>
              <span class="hint">{rows.length} / {maxNodes} nodes · {published} published</span>
              <button type="button" class="btn small" disabled={full || moving} onclick={() => insert({ lane: steps, index: steps.length, depth: 0 })}><Plus />Add node</button>
            </div>
            {#if moving}
              <div class="notice items-center justify-between py-2" role="status">
                Select a connection to move “{current?.node.id}” here.
                <button type="button" class="link" onclick={() => moving = false}>Cancel</button>
              </div>
            {:else}
              <div class="row gap-1">
                <select aria-label="Jump to node" value={selected} onchange={event => select(Number(event.currentTarget.value))}>
                  <option value={0}>Source file · Matching rules</option>
                  {#each rows as pos (pos.node.key)}
                    <option value={pos.node.key}>{'— '.repeat(pos.depth)}{pos.parent ? (pos.parent.node.then === pos.lane ? 'Yes: ' : 'No: ') : ''}{pos.node.id} · {processorName(pos.node.processor)}</option>
                  {/each}
                </select>
                <button class="icon-btn" type="button" title="Center selected node" aria-label="Center selected node" onclick={() => graph.reveal(selected)}><LocateFixed /></button>
              </div>
            {/if}
            {#if error}<p class="error" role="alert">{error}</p>{/if}
          </div>
          <WorkflowGraph bind:this={graph} {steps} {rows} {selected} {moving} {select} {insert} ruleCount={rules.length}
            template={() => add(mediaChain, { lane: steps, index: 0, depth: 0 })} />
        </section>

        <section class="panel inspector" bind:this={inspector} aria-label="Node inspector">
          <div class="panel-head sticky top-0 z-10 gap-2 rounded-t-[13px] bg-white p-4">
            <h2 class="row gap-2"><span class="tile size-8 rounded-lg"><Icon size={17} /></span>{title}</h2>
            <button type="button" class="btn small return" onclick={showGraph}><ArrowUp />Graph</button>
            {#if current}
              {const pos = $derived(current)}
              <div class="row gap-0.5">
                <button type="button" class="icon-btn" aria-label="Move node up" title="Move up" disabled={!pos.index} onclick={() => move(pos, { ...pos, index: pos.index - 1 })}><ArrowUp /></button>
                <button type="button" class="icon-btn" aria-label="Move node down" title="Move down" disabled={pos.index === pos.lane.length - 1} onclick={() => move(pos, { ...pos, index: pos.index + 2 })}><ArrowDown /></button>
                <button type="button" class="icon-btn" aria-pressed={moving} aria-label="Move node to another connection" title="Move to another connection" onclick={() => { moving = !moving; showGraph() }}><Move /></button>
                <button type="button" class="icon-btn danger" aria-label="Delete node" title="Delete node" disabled={!!inUse} onclick={() => remove(pos)}><Trash2 /></button>
              </div>
            {/if}
          </div>
          <div class="p-4 sm:p-5">
            {#if error}<p class="error mb-4">{error}</p>{/if}
            <div hidden={selected !== 0} data-inspector="0">
              <div class="stack gap-4">
                <div><h3>Matching rules</h3>
                  <p class="hint mt-1">All rules must match, even for manual jobs. Leave empty to match all files. Text is case-sensitive; include the dot in extensions.</p>
                </div>
                <Conditions bind:rules />
                {#if hasMedia}
                  <div class="notice flex-wrap"><Info size={17} />
                    {#if videoRule}The video codec rule limits this workflow to files with detected video.
                    {:else}Require a video codec to avoid sending non-video files to media nodes.
                      <button type="button" class="link" onclick={addVideoRule}>Add video rule</button>
                    {/if}
                  </div>
                {/if}
                <div class="stack gap-2 border-t border-line pt-4">
                  <h3>Building a route</h3>
                  <p class="hint">Use + on a connection to insert a node. A branch runs its Yes or No route, then rejoins the main path.</p>
                  <p class="hint">Media settings apply to every following mux on the selected route. Another node of the same kind replaces that group of settings. Each mux produces one file from the source.</p>
                  <p class="hint">File nodes can use earlier results on their route. A skipped input skips its dependents. Only published outputs are kept in staging.</p>
                </div>
              </div>
            </div>
            {#each rows as pos (pos.node.key)}
              {const node = $derived(pos.node)}
              {#if node.opened}
                {const branch = $derived(node.processor === 'flow.branch')}
                {const file = $derived(isFile(node.processor))}
                <div hidden={node.key !== selected} data-inspector={node.key}>
                  <div class="stack gap-4">
                    <label>Node ID
                      <input required maxlength="48" pattern="[A-Za-z][A-Za-z0-9_\-]*" title="Start with a letter, followed by letters, numbers, hyphens or underscores" spellcheck="false" bind:value={node.id} />
                    </label>
                    {#if node.id === 'source' || rows.some(p => p.node.key !== node.key && p.node.id === node.id)}<p class="error">Each node needs a unique ID. “source” is reserved.</p>{/if}
                    {#if branch}
                      <p class="hint">Take the Yes route if all source conditions match. Otherwise take No. An empty route continues directly to the rejoin.</p>
                      <Conditions bind:rules={node.when} step />
                      {#if !node.when.length}<p class="error">Add at least one branch condition.</p>{/if}
                      <button type="button" class="btn justify-self-start" onclick={() => { [node.then, node.else] = [node.else, node.then]; select(node.key, false) }}><ArrowLeftRight />Swap Yes and No routes</button>
                    {:else if file}
                      <label>Processor
                        <select value={node.processor} onchange={event => changeFileProcessor(node, event.currentTarget.value)}>
                          {#if !isProcessor(node.processor)}<option value={node.processor} disabled>Unknown processor</option>{/if}
                          {#each fileProcessors as processor}<option value={processor}>{processorName(processor)}</option>{/each}
                        </select>
                      </label>
                      <label>Input
                        <select bind:value={node.input} disabled={node.processor === 'media.render'}>
                          <option value={0}>Source file</option>
                          {#if node.input < 0}<option value={-1} disabled>Missing input</option>{/if}
                          {#each inputs(pos) as earlier}<option value={earlier.key}>{earlier.id} · {processorName(earlier.processor)}</option>{/each}
                        </select>
                      </label>
                      {#if inUse}<p class="hint">Another node uses this output. Change its input before deleting this node.</p>{/if}
                      {#if !isProcessor(node.processor)}
                        <p class="error">This processor is unavailable. Choose another processor or delete this node.</p>
                      {:else if node.processor === 'media.transcode'}
                        <Transcode bind:config={node.config} />
                      {:else if node.processor === 'media.render'}
                        <MediaRender processor={node.processor} bind:config={node.config} />
                      {/if}
                      <div>
                        <label class="check"><input type="checkbox" bind:checked={node.publish} />Publish output</label>
                        <p class="hint mt-1 ml-6">{node.publish ? 'Keep this result in /staging as an artifact.' : 'Use as an intermediate result only.'}</p>
                      </div>
                      <div class="grid gap-2 border-t border-line pt-4">
                        <p class="hint">{node.when.length ? 'Run only if all these source conditions match.' : 'No additional conditions for this node.'}</p>
                        <Conditions bind:rules={node.when} step />
                      </div>
                    {:else}
                      <p class="hint">Applies to following muxes on this route until replaced by another {processorName(node.processor)} node.</p>
                      <MediaRender processor={node.processor} bind:config={node.config} />
                    {/if}
                  </div>
                </div>
              {/if}
            {/each}
          </div>
        </section>
      </div>
    </fieldset>
  </form>
{/if}

{#if target}
  <Dialog title="Add node" close={() => target = undefined}>
    <div class="stack gap-4">
      <div class="stack gap-2">
        <button type="button" class="btn primary" disabled={rows.length + mediaChain.length > maxNodes} onclick={() => add(mediaChain)}><Film />Add media chain · {mediaChain.length} nodes</button>
        <p class="hint">Copy tracks to MKV with editable settings, or add individual nodes below.</p>
      </div>
      <div class="grid gap-2 sm:grid-cols-2">
        {@render choice('flow.branch', target.depth >= maxDepth)}
        {@render choice('media.render')}
      </div>
      {#if target.depth >= maxDepth}<p class="hint">Maximum branch depth reached ({maxDepth}).</p>{/if}
      <div>
        <h3 class="mb-2">Media settings</h3>
        <div class="grid gap-2 sm:grid-cols-2">{#each settings as processor}{@render choice(processor)}{/each}</div>
      </div>
      <div>
        <h3 class="mb-2">File processing</h3>
        <div class="grid gap-2 sm:grid-cols-2">{#each fileProcessors as processor}{#if processor !== 'media.render'}{@render choice(processor)}{/if}{/each}</div>
      </div>
    </div>
  </Dialog>
{/if}

{#if removing && current}
  {const pos = $derived(current)}
  <Dialog title="Delete branch?" close={() => removing = false}>
    <p class="break-path">Delete “{pos.node.id}” and all nodes in its Yes and No routes?</p>
    <div class="actions mt-5">
      <button class="btn" type="button" onclick={() => removing = false}>Cancel</button>
      <button class="btn destructive" type="button" onclick={() => remove(pos)}><GitBranch />Delete branch</button>
    </div>
  </Dialog>
{/if}

<style>
  .workspace { display: grid; grid-template-columns: minmax(0, 1fr) minmax(360px, 45%); align-items: start; gap: 16px; }
  .graph, .inspector { scroll-margin-top: 78px; }
  .inspector { max-height: calc(clamp(450px, 69dvh, 850px) + 110px); overflow: auto; }
  .inspector :global(input), .inspector :global(select) { scroll-margin-top: 150px; }
  .inspector :global(input:user-invalid) { border-color: #b42335; }
  .return { display: none; }
  @media (max-width: 819px) {
    .workspace { grid-template-columns: minmax(0, 1fr); }
    .inspector { max-height: none; overflow: visible; }
    .inspector .panel-head { top: 63px; }
    .return { display: inline-flex; }
  }
</style>
