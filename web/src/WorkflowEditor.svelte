<script lang="ts">
  import { untrack } from 'svelte'
  import { ArrowDown, ArrowLeft, ArrowUp, Info, Plus, Save, Trash2 } from '@lucide/svelte'
  import { action, api, app } from './api.svelte'
  import { isProcessor, processorName, processors } from './format'
  import { readProfiles } from './render'
  import type { Condition, Processor, Snapshot, Step, Workflow } from './types'
  import Conditions from './Conditions.svelte'
  import Transcode from './Transcode.svelte'
  import MediaRender from './MediaRender.svelte'

  let { data, section }: { data: Snapshot; section: string } = $props()
  // Keep a private versioned draft. Refreshes must never rebase unsaved changes.
  const original = untrack(() => data.workflows.find(w => w.id === Number(section)))
  const existing = original?.steps ?? []
  let name = $state(original?.name ?? '')
  let libraryId = $state(original?.libraryId ?? 0)
  let automatic = $state(original?.automatic ?? false)
  let rules = $state<Condition[]>(structuredClone(original?.rules ?? []))
  let error = $state('')
  let nextKey = existing.length + 1

  // Dependencies use stable numeric keys while IDs are being edited. Zero is the source.
  interface DraftStep extends Omit<Step, 'input'> {
    key: number
    input: number
    drafts?: Partial<Record<Processor, Step['config']>>
  }
  function newStep(): DraftStep {
    const key = nextKey++
    return { key, id: `step${key}`, processor: 'file.copy', input: 0, publish: true, when: [], config: {} }
  }
  let steps = $state<DraftStep[]>(original ? existing.map((step, index) => {
    const draft = structuredClone(step)
    draft.config ??= {}
    draft.when ??= []
    const render = step.processor === 'media.render'
    if (render && draft.config.container === 'mp4' && draft.config.attachments === 'true') draft.config.attachments = 'false'
    const input = render ? 0 : existing.findIndex(other => other.id === step.input) + 1
    return { ...draft, key: index + 1, input }
  }) : [newStep()])

  const busy = $derived(app.pending.has('workflow'))
  const unsupported = $derived(steps.some(step => !isProcessor(step.processor)))
  const hasVideo = $derived(steps.some(step => isProcessor(step.processor) && step.processor.startsWith('media.')))
  const videoRule = $derived(rules.some(rule => rule.field === 'media.videoCodec'))
  const published = $derived(steps.filter(step => step.publish).length)
  const current = $derived(data.workflows.find(w => w.id === original?.id))
  const stale = $derived(original && original.version !== current?.version)

  function selectProcessor(step: DraftStep, processor: string) {
    if (!isProcessor(processor)) return
    if (isProcessor(step.processor)) {
      step.drafts ??= {}
      step.drafts[step.processor] = step.config
    }
    step.processor = processor
    if (processor === 'media.render') step.input = 0
    step.config = step.drafts?.[processor] ?? (processor === 'media.transcode'
      ? { codec: 'libx264', crf: '23', preset: 'medium', container: 'mp4' } : {})
    if (processor.startsWith('media.') && !videoRule && !original && steps.length === 1) addVideoRule()
  }

  function addVideoRule() {
    rules.push({ field: 'media.videoCodec', op: 'exists', value: '' })
  }

  function move(index: number, offset: number) {
    const [step] = steps.splice(index, 1)
    steps.splice(index + offset, 0, step)
  }

  function conditions(items: Condition[]) {
    return items.map(({ field, op, value }) => ({ field, op, value: op === 'exists' ? '' : value }))
  }

  async function save(event: SubmitEvent) {
    event.preventDefault()
    if (!published || unsupported || stale || busy) return
    error = ''
    for (const step of steps) {
      if (step.processor === 'media.render' && !readProfiles(step.config.videoProfiles)) {
        error = `Reset the unreadable video profiles in ${step.id} before saving.`
        return
      }
    }
    const ids = new Map(steps.map(step => [step.key, step.id]))
    const workflow = {
      ...(original && { id: original.id, version: original.version }),
      name: name.trim(), libraryId, automatic, rules: conditions(rules),
      steps: steps.map(({ id, processor, input, config, when, publish }) => ({
        id, processor, input: input === 0 ? 'source' : ids.get(input), config, when: conditions(when), publish,
      })),
    }
    const ok = await action('workflow', () => api<Workflow>('/workflows', workflow),
      original ? 'New workflow version saved.' : 'Workflow created.', text => error = text)
    if (ok) location.hash = 'workflows'
  }
</script>

<a href="#workflows" class="link mb-4"><ArrowLeft size={15} />Workflows</a>
{#if section !== 'new' && !original}
  <p class="error">This workflow is not available. It may have been archived.</p>
{:else}
  <h1>{original ? 'Edit workflow' : 'New workflow'}</h1>
  <p class="mt-1 mb-6 text-muted">{original ? `Editing v${original.version}. Saving creates a new version without changing existing jobs.` : 'Set file requirements and build a sequence of processing steps.'}</p>
  <form class="max-w-5xl" onsubmit={save}>
    <fieldset class="stack" disabled={busy}>
      <section class="panel pad stack">
        <div class="grid gap-4 sm:grid-cols-2">
          <label>Workflow name<input required maxlength="100" placeholder="Archive originals" bind:value={name} /></label>
          <label>Library
            <select bind:value={libraryId}>
              <option value={0}>All libraries</option>
              {#if libraryId && !data.libraries.some(l => l.id === libraryId)}<option value={libraryId} disabled>Removed library</option>{/if}
              {#each data.libraries as library}<option value={library.id}>{library.name}</option>{/each}
            </select>
          </label>
        </div>
        <div>
          <label class="check"><input type="checkbox" bind:checked={automatic} />Run automatically on scan</label>
          <p class="hint mt-1 ml-6">{automatic ? 'Matching file revisions are queued on scan for this workflow version.' : 'Manual only. Choose files from Libraries to run this workflow.'}</p>
        </div>
      </section>
      <section class="panel pad stack gap-3">
        <div><h2>Matching rules</h2>
          <p class="hint mt-1">All rules must match, even for manual jobs. Leave empty to match all files. Text is case-sensitive; include the dot in extensions.</p>
        </div>
        <Conditions bind:rules />
        {#if hasVideo}
          <div class="notice flex-wrap"><Info size={17} />
            {#if videoRule}The video codec rule limits this workflow to files with detected video.
            {:else}Require a video codec to avoid sending non-video files to media steps.
              <button type="button" class="link" onclick={addVideoRule}>Add video rule</button>
            {/if}
          </div>
        {/if}
      </section>
      <div class="mt-2">
        <h2>Processing steps</h2>
        <p class="hint mt-1">Steps run in order. Use the source file or an earlier result. Steps that depend on a skipped result are skipped too.</p>
      </div>
      {#each steps as step, i (step.key)}
        {const inUse = $derived(steps.some(other => other.input === step.key))}
        {const invalidId = $derived(step.id === 'source' || steps.some(other => other.key !== step.key && other.id === step.id))}
        <section class="panel">
          <div class="panel-head py-3">
            <h3 class="row"><span class="tile size-7 rounded-lg text-[13px]">{i + 1}</span>{processorName(step.processor)}</h3>
            <div class="flex gap-1">
              <button type="button" class="icon-btn" aria-label="Move step {i + 1} up" title="Move up" disabled={i === 0 || step.input === steps[i - 1]?.key} onclick={() => move(i, -1)}><ArrowUp /></button>
              <button type="button" class="icon-btn" aria-label="Move step {i + 1} down" title="Move down" disabled={i === steps.length - 1 || steps[i + 1]?.input === step.key} onclick={() => move(i, 1)}><ArrowDown /></button>
              <button type="button" class="icon-btn danger" aria-label="Remove step {i + 1}" title="Remove step" disabled={inUse || steps.length === 1} onclick={() => steps.splice(i, 1)}><Trash2 /></button>
            </div>
          </div>
          <div class="pad stack gap-4">
            <div class="grid gap-3 md:grid-cols-[minmax(0,0.8fr)_minmax(0,1fr)_minmax(0,1fr)]">
              <label>Step ID
                <input required maxlength="48" pattern="[A-Za-z][A-Za-z0-9_\-]*" title="Start with a letter, followed by letters, numbers, hyphens or underscores" bind:value={step.id} spellcheck="false" />
              </label>
              <label>Processor
                <select value={step.processor} onchange={event => selectProcessor(step, event.currentTarget.value)}>
                  {#if !isProcessor(step.processor)}<option value={step.processor} disabled>Unknown processor</option>{/if}
                  {#each Object.entries(processors) as [value, title]}<option {value}>{title}</option>{/each}
                </select>
              </label>
              <label>Input
                <select bind:value={step.input} disabled={step.processor === 'media.render'}>
                  <option value={0}>Source file</option>
                  {#each steps.slice(0, i) as earlier}<option value={earlier.key}>{earlier.id} · {processorName(earlier.processor)}</option>{/each}
                </select>
              </label>
            </div>
            {#if invalidId}<p class="error">Each step needs a unique ID. “source” is reserved.</p>{/if}
            {#if inUse}<p class="hint">Another step uses this output. Change its input before removing or moving this step past it.</p>{/if}
            {#if !isProcessor(step.processor)}
              <p class="error">This processor is no longer available. Choose another processor to replace its settings or remove this step before saving.</p>
            {:else if step.processor === 'media.transcode'}
              <Transcode bind:config={step.config} />
            {:else if step.processor === 'media.render'}
              <MediaRender bind:config={step.config} />
            {/if}
            <div>
              <label class="check"><input type="checkbox" bind:checked={step.publish} />Publish output</label>
              <p class="hint mt-1 ml-6">{step.publish ? 'Keep this result in /staging as an artifact.' : 'Use as an intermediate result only.'}</p>
            </div>
            <div class="grid gap-2 border-t border-line pt-4">
              <p class="hint">{step.when.length ? 'Run only if all these source conditions match.' : 'No additional conditions for this step.'}</p>
              <Conditions bind:rules={step.when} step />
            </div>
          </div>
        </section>
      {/each}
      <button class="btn justify-self-start" type="button" disabled={steps.length >= 32} onclick={() => steps.push(newStep())}><Plus />Add step</button>
      {#if !published}<p class="error" role="alert">Publish at least one output.</p>{/if}
      {#if stale}<p class="error" role="alert">This workflow has changed or been archived. Reopen it from Workflows to edit the latest version.</p>{/if}
      {#if error}<p class="error" role="alert">{error}</p>{/if}
      <div class="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-5">
        <span class="hint">{steps.length} of 32 steps · {published} published</span>
        <div class="actions">
          <a href="#workflows" class="btn">Cancel</a>
          <button class="btn primary" disabled={!published || unsupported || stale || !name.trim() || steps.some(step => step.id === 'source') || new Set(steps.map(step => step.id)).size !== steps.length}>
            <Save />{busy ? 'Saving…' : original ? 'Save new version' : 'Create workflow'}
          </button>
        </div>
      </div>
    </fieldset>
  </form>
{/if}
