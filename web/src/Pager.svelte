<script lang="ts">
  import { ChevronLeft, ChevronRight } from '@lucide/svelte'
  import { pageSize } from './page.svelte'
  import { count } from './format'

  let { number, total, onPage }: { number: number; total: number; onPage: (page: number) => void } = $props()
</script>

{#if total > pageSize}
  <div class="row justify-between border-t border-line px-4 py-3">
    <span class="hint">{count((number - 1) * pageSize + 1)}–{count(Math.min(number * pageSize, total))} of {count(total)}</span>
    <div class="actions">
      <button class="btn small" aria-label="Previous page" disabled={number === 1} onclick={() => onPage(number - 1)}><ChevronLeft /></button>
      <button class="btn small" aria-label="Next page" disabled={number * pageSize >= total} onclick={() => onPage(number + 1)}><ChevronRight /></button>
    </div>
  </div>
{/if}
