<script lang="ts">
  import type { Snippet } from 'svelte'
  import type { Folder } from '@lucide/svelte'

  let { icon: Icon, title, text, children }: {
    icon: typeof Folder; title: string; text: string; children?: Snippet
  } = $props()
</script>

<div class="flex flex-col items-center px-5 py-12 text-center">
  <span class="tile mb-4 size-13 rounded-2xl"><Icon size={25} strokeWidth={1.7} /></span>
  <h3 class="text-base">{title}</h3>
  <p class="mt-1.5 max-w-sm text-muted">{text}</p>
  {#if children}<div class="mt-5">{@render children()}</div>{/if}
</div>
