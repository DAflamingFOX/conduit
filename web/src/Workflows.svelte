<script lang="ts">
  import { Archive, ArrowRight, GitBranch, GitMerge, Pencil, Plus, Workflow as WorkflowIcon } from '@lucide/svelte'
  import { app } from './api.svelte'
  import { processorName } from './format'
  import { renderSummary } from './render'
  import { legacyRender, summary } from './workflow'
  import type { Snapshot, Step, Workflow } from './types'
  import Header from './Header.svelte'
  import Empty from './Empty.svelte'
  import WorkflowEditor from './WorkflowEditor.svelte'

  let { data, section }: { data: Snapshot; section?: string } = $props()

  function totals(steps: Step[], counts = { nodes: 0, published: 0, branches: 0 }) {
    for (const step of steps) {
      counts.nodes++
      if (step.publish) counts.published++
      if (step.processor === 'flow.branch') {
        counts.branches++
        if (step.then) totals(step.then, counts)
        if (step.else) totals(step.else, counts)
      }
    }
    return counts
  }

  function describe(step: Step) {
    const config = step.config ?? {}
    if (step.processor === 'media.render' && legacyRender(config)) return renderSummary(config)
    return summary({ ...step, config })
  }

  function archive(workflow: Workflow) {
    app.confirm = {
      title: 'Archive workflow?', description: `“${workflow.name}” will no longer be available for new jobs. Existing jobs keep their workflow versions.`,
      path: `/workflows/${workflow.id}`, method: 'DELETE', label: 'Archive workflow', success: 'Workflow archived.',
    }
  }
</script>

{#snippet route(steps: Step[])}
  <div class="row flex-wrap gap-2">
    {#each steps as step, index}
      {const detail = $derived(describe(step))}
      {#if index}<ArrowRight class="text-slate-400" size={15} />{/if}
      {#if step.processor === 'flow.branch'}
        <div class="basis-full border-l-2 border-violet-200 pl-3">
          <p class="row break-path text-xs font-semibold text-violet-800"><GitBranch size={14} />{step.id} · {detail}</p>
          {#each ['Yes', 'No'] as answer, arm}
            {const children = $derived(arm ? step.else : step.then)}
            <div class="my-2 grid min-w-0 grid-cols-[2rem_minmax(0,1fr)] items-start text-xs">
              <strong class="pt-1.5 text-muted">{answer}</strong>
              {#if children?.length}{@render route(children)}{:else}<span class="pt-1.5 text-muted">Continue</span>{/if}
            </div>
          {/each}
          <p class="row text-xs text-muted"><GitMerge size={14} />Rejoin</p>
        </div>
      {:else}
        <span class="tag min-w-0 bg-slate-50 px-3 py-2 text-slate-700" title="{step.id}{step.input && ` · Input: ${step.input}`}{step.publish ? ' · Published' : ''}">
          <span>{processorName(step.processor)}{#if detail} · {detail}{/if}</span>
        </span>
      {/if}
    {/each}
  </div>
{/snippet}

{#if section}
  {#key section}
    {#key data.workflows.some(workflow => workflow.id === Number(section))}
      <WorkflowEditor {data} {section} />
    {/key}
  {/key}
{:else}
  <Header title="Workflows" subtitle="Define matching rules, processing steps and published outputs.">
    <a href="#workflows/new" class="btn primary"><Plus />New workflow</a>
  </Header>
  {#if !data.workflows.length}
    <section class="panel"><Empty icon={WorkflowIcon} title="Create your first workflow" text="Start with a file copy, compress with Gzip or build a video workflow. You can run it manually before turning on automatic processing.">
      <a href="#workflows/new" class="link">Create workflow <ArrowRight size={15} /></a>
    </Empty></section>
  {:else}
    <div class="stack gap-4">
      {#each data.workflows as workflow (workflow.id)}
        {const scope = $derived(workflow.libraryId ? data.libraries.find(l => l.id === workflow.libraryId)?.name || 'Removed library' : 'All libraries')}
        {const counts = $derived(totals(workflow.steps))}
        <article class="panel pad">
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div class="min-w-0 break-path">
              <div class="row flex-wrap">
                <a class="min-w-0 hover:text-accent" href="#workflows/{workflow.id}"><h2>{workflow.name}</h2></a>
                <span class="tag">v{workflow.version}</span>
                <span class="tag {workflow.automatic ? 'bg-teal-50 text-accent' : ''}">{workflow.automatic ? 'Automatic' : 'Manual'}</span>
              </div>
              <p class="hint mt-1.5">{scope} · {workflow.rules?.length ?? 0} {workflow.rules?.length === 1 ? 'rule' : 'rules'} · {counts.nodes} {counts.nodes === 1 ? 'node' : 'nodes'} · {counts.published} published</p>
            </div>
            <div class="actions">
              <a class="btn small" href="#analysis/workflow-{workflow.id}">Analyze</a>
              <a class="btn small" href="#workflows/{workflow.id}"><Pencil />Edit</a>
              <button class="btn small" onclick={() => archive(workflow)}><Archive />Archive</button>
            </div>
          </div>
          {#if counts.branches || counts.nodes > 6}
            <details class="mt-4">
              <summary class="text-sm font-semibold text-accent">View route{counts.branches ? ` · ${counts.branches} ${counts.branches === 1 ? 'branch' : 'branches'}` : ''}</summary>
              <div class="mt-3 overflow-auto">{@render route(workflow.steps)}</div>
            </details>
          {:else}
            <div class="mt-4">{@render route(workflow.steps)}</div>
          {/if}
        </article>
      {/each}
    </div>
  {/if}
{/if}
