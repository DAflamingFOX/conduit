<script lang="ts">
  import { Search } from '@lucide/svelte'
  import type { Page } from './page.svelte'
  let { page, label }: { page: Page<unknown>; label: string } = $props()
</script>

<div class="relative w-full sm:w-64">
  <Search size={17} class="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-muted" />
  <input class="pl-9" type="search" placeholder={label} aria-label={label} value={page.query} oninput={event => page.search(event.currentTarget.value)} />
</div>
