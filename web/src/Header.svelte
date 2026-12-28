<script lang="ts">
  import type { Snippet } from 'svelte'
  import { RefreshCw } from '@lucide/svelte'
  import { app, refresh } from './api.svelte'

  let { title, subtitle, children }: { title: string; subtitle: string; children?: Snippet } = $props()
</script>

<header class="mb-6 flex flex-wrap items-center justify-between gap-4 sm:mb-8">
  <div>
    <h1>{title}</h1>
    <p class="mt-1 text-muted">{subtitle}</p>
  </div>
  <div class="actions">
    <button class="btn w-10 p-0" title="Refresh data" aria-label="Refresh data" disabled={app.refreshing} onclick={() => refresh(true, 0)}>
      <RefreshCw class={app.refreshing ? 'animate-spin' : ''} />
    </button>
    {@render children?.()}
  </div>
</header>
