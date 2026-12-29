<script lang="ts">
  import { action, api, app, message } from './api.svelte'
  import { bytes, processorName } from './format'
  import type { AnalysisItem } from './types'
  import Dialog from './Dialog.svelte'
  import Badge from './Badge.svelte'

  let { path, editable, close, saved }: { path: string; editable: boolean; close: () => void; saved: () => void } = $props()
  let item = $state.raw<AnalysisItem>()
  let error = $state('')
  let reload = $state(0)
  let excluded = $state(false)
  let reviewed = $state(false)
  let keepIndices = $state<number[]>([])
  let nativeLanguages = $state('')
  const busy = $derived(app.pending.has('analysis'))
  const canEdit = $derived(editable && item && !item.jobId && !item.details.duplicate)
  const changed = $derived(item && (nativeLanguages !== (item.overrides.nativeLanguages ?? '') ||
    JSON.stringify(keepIndices) !== JSON.stringify(item.overrides.keepIndices ?? [])))

  $effect(() => {
    void reload
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)])
    error = ''
    item = undefined
    api<AnalysisItem>(path, undefined, 'GET', signal).then(result => {
      if (controller.signal.aborted) return
      excluded = result.excluded
      reviewed = result.reviewed
      nativeLanguages = result.overrides.nativeLanguages ?? ''
      keepIndices = [...(result.overrides.keepIndices ?? [])]
      item = result
    }).catch(reason => { if (!controller.signal.aborted) error = message(reason) })
    return () => controller.abort()
  })

  async function save() {
    error = ''
    const corrections = changed
    const input = { excluded, reviewed: !corrections && reviewed, keepIndices, nativeLanguages }
    if (await action('analysis', () => api(path, input, 'PUT'), 'File review saved.', text => error = text)) {
      saved()
      if (corrections) reload++
      else close()
    }
  }
</script>

<Dialog title="File review" {busy} {close}>
  <div class="stack break-path">
    {#if item}
      <div><h3>{item.path}</h3><p class="hint mt-1">{bytes(item.size)} · <Badge status={item.category} /></p></div>
      {#each item.details.reasons ?? [] as reason}<p class="notice">{reason}</p>{/each}
      {#each item.details.operations ?? [] as op}
        {const preview = $derived(op.preview?.details)}
        <section class="stack gap-3">
          <h2>{processorName(op.kind)} · {op.id}</h2>
          {#if preview}
            <p>Video: {preview.videoAction} {preview.profile || ''} · {preview.container} · Chapters: {preview.chapters}</p>
            {#each op.preview?.reasons ?? [] as reason}
              {#if !item.details.reasons?.includes(reason)}<p class="notice">{reason}</p>{/if}
            {/each}
            {#each preview.streams ?? [] as stream}
              <div class={['rounded-lg border border-line p-3', { 'bg-rose-50': stream.action === 'drop', 'bg-teal-50': stream.action === 'mix' }]}>
                <strong>#{stream.index} {stream.kind} · {stream.codec} → {stream.action === 'mix' ? 'add stereo mix' : stream.action} {stream.outputCodec || ''}</strong>
                <p class="hint">{[stream.language, stream.tag, stream.label, stream.layout || (stream.channels ? `${stream.channels} ch` : ''),
                  stream.default && 'default', stream.forced && 'forced', stream.original && 'original', stream.dub && 'dub',
                  stream.commentary && 'commentary', stream.uncertain && 'uncertain'].filter(Boolean).join(' · ')}</p>
                {#if stream.outputLabel || stream.outputDefault}<p class="hint">Output: {stream.outputLabel} {stream.outputDefault ? '(default)' : ''}</p>{/if}
                <p class="mt-1 text-sm">{stream.reason}</p>
                {#if stream.evidence}<p class="hint">Evidence: {stream.evidence}</p>{/if}
                {#if canEdit && item.details.correctable && stream.action !== 'mix' && ['audio', 'subtitle'].includes(stream.kind)}
                  <label class="check mt-2"><input type="checkbox" disabled={busy} bind:group={keepIndices} value={stream.index} />Always keep #{stream.index}</label>
                {/if}
              </div>
            {/each}
          {:else}<p class="hint">Stream changes unknown for this operation.</p>{/if}
          <details><summary class="link">Active settings and outputs</summary>
            <pre class="mt-2 text-xs whitespace-pre-wrap">{JSON.stringify({ settings: op.config, outputs: op.outputs }, null, 2)}</pre>
          </details>
        </section>
      {/each}
      {#if item.details.operations?.length}
        <div class="hint">Required: {item.details.required?.join(', ') || 'None'}<br />Matching online workers at analysis: {item.details.workers?.join(', ') || 'None'}</div>
        <p class="hint">Admission budget:
          {#if item.details.cacheBudgetBytes != null && item.details.stageBudgetBytes != null}
            {bytes(item.details.cacheBudgetBytes)} cache · {bytes(item.details.stageBudgetBytes)} staging. Free space floors apply separately. Actual usage can vary.
          {:else}Unavailable{/if}
        </p>
      {/if}
      {#if canEdit}
        {#if item.details.correctable}
          <label>Additional native languages<input disabled={busy} bind:value={nativeLanguages} placeholder="jpn, eng" />
            <span class="hint">Comma-separated ISO codes. These protections only keep tracks for this file; they do not relabel them.</span>
          </label>
        {/if}
        <label class="check"><input type="checkbox" disabled={busy} bind:checked={excluded} />Exclude from queueing</label>
        {#if changed}<p class="notice">Saving corrections recalculates the proposal and clears the prior review. Check the new decisions before queueing.</p>
        {:else if item.details.needsReview || item.details.protected || item.details.provisional}<label class="check"><input type="checkbox" disabled={busy} bind:checked={reviewed} />I reviewed the proposed changes and warnings for staging.</label>{/if}
      {:else}<p class="hint">Read-only report</p>{/if}
    {:else if !error}<p role="status">Loading decisions…</p>{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="actions"><button class="btn" disabled={busy} onclick={close}>Close</button>
      {#if canEdit}<button class="btn primary" disabled={busy} onclick={save}>{changed ? 'Apply corrections' : 'Save review'}</button>{/if}
    </div>
  </div>
</Dialog>
