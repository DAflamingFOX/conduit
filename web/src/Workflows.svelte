<script lang="ts">
  import { Archive, ArrowRight, Pencil, Plus, Workflow as WorkflowIcon } from '@lucide/svelte'
  import { app } from './api.svelte'
  import { processorName } from './format'
  import { renderSummary } from './render'
  import type { Snapshot, Workflow } from './types'
  import Header from './Header.svelte'
  import Empty from './Empty.svelte'
  import WorkflowEditor from './WorkflowEditor.svelte'

  let { data, section }: { data: Snapshot; section?: string } = $props()

  function archive(workflow: Workflow) {
    app.confirm = {
      title: 'Archive workflow?', description: `“${workflow.name}” will no longer be available for new jobs. Existing jobs keep their workflow versions.`,
      path: `/workflows/${workflow.id}`, method: 'DELETE', label: 'Archive workflow', success: 'Workflow archived.',
    }
  }
</script>

{#if section}
  {#key section}<WorkflowEditor {data} {section} />{/key}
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
        <article class="panel pad">
          <div class="flex flex-wrap items-start justify-between gap-3">
            <div class="min-w-0 break-path">
              <div class="row flex-wrap">
                <a class="min-w-0 hover:text-accent" href="#workflows/{workflow.id}"><h2>{workflow.name}</h2></a>
                <span class="tag">v{workflow.version}</span>
                <span class="tag {workflow.automatic ? 'bg-teal-50 text-accent' : ''}">{workflow.automatic ? 'Automatic' : 'Manual'}</span>
              </div>
              <p class="hint mt-1.5">{scope} · {workflow.rules.length} {workflow.rules.length === 1 ? 'rule' : 'rules'} · {workflow.steps.filter(step => step.publish).length} published</p>
            </div>
            <div class="actions">
              <a class="btn small" href="#workflows/{workflow.id}"><Pencil />Edit</a>
              <button class="btn small" onclick={() => archive(workflow)}><Archive />Archive</button>
            </div>
          </div>
          <div class="row mt-5 flex-wrap gap-2">
            {#each workflow.steps as step, index}
              {#if index}<ArrowRight class="text-slate-400" size={15} />{/if}
              <span class="tag min-w-0 bg-slate-50 px-3 py-2 text-slate-700" title="{step.id} · Input: {step.input}">
                <span>{processorName(step.processor)}{#if step.processor === 'media.render'} · {renderSummary(step.config ?? {})}{:else if step.processor === 'media.transcode' && step.config?.codec} · {step.config.codec}{/if}</span>
              </span>
            {/each}
          </div>
        </article>
      {/each}
    </div>
  {/if}
{/if}
