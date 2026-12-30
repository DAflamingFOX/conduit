<script lang="ts">
  import { LoaderCircle } from '@lucide/svelte'
  import type { Page } from './page.svelte'
  import Pager from './Pager.svelte'

  let { page }: { page: Page<unknown> } = $props()
</script>

{#if page.error}
  <div class="error m-4 items-center" role="alert">
    <span class="grow">{page.error}</span><button class="btn small shrink-0" onclick={() => page.reload++}>Try again</button>
  </div>
{:else if page.loading && !page.total}
  <div class="row justify-center p-8 text-muted" role="status"><LoaderCircle class="animate-spin" size={18} /> Loading…</div>
{:else}
  <Pager number={page.number} total={page.total} onPage={number => page.number = number} />
{/if}
