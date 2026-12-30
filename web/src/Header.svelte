<script lang="ts">
  import type { Snippet } from 'svelte'

  let { title, subtitle, children }: { title: string; subtitle: string; children?: Snippet } = $props()
</script>

<header class="mb-6 flex flex-wrap items-center justify-between gap-4 sm:mb-8">
  <div>
    <h1>{title}</h1>
    <p class="mt-1 text-muted">{subtitle}</p>
  </div>
  {#if children}<div class="actions">{@render children()}</div>{/if}
</header>
