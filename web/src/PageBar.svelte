<script lang="ts">
  import { ChevronLeft, ChevronRight, LoaderCircle } from '@lucide/svelte'
  import { pageSize, type Page } from './page.svelte'
  import { count } from './format'
  let { page }: { page: Page<unknown> } = $props()
</script>

{#if page.error}
  <div class="error m-4 items-center" role="alert">
    <span class="grow">{page.error}</span><button class="btn small shrink-0" onclick={() => page.reload++}>Try again</button>
  </div>
{:else if page.loading && !page.total}
  <div class="row justify-center p-8 text-muted" role="status"><LoaderCircle class="animate-spin" size={18} /> Loading…</div>
{:else if page.total > pageSize}
  <div class="row justify-between border-t border-line px-4 py-3">
    <span class="hint">{count((page.number - 1) * pageSize + 1)}–{count(Math.min(page.number * pageSize, page.total))} of {count(page.total)}</span>
    <div class="actions">
      <button class="btn small" aria-label="Previous page" disabled={page.number === 1} onclick={() => page.number--}><ChevronLeft /></button>
      <button class="btn small" aria-label="Next page" disabled={page.number * pageSize >= page.total} onclick={() => page.number++}><ChevronRight /></button>
    </div>
  </div>
{/if}
