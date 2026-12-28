<script lang="ts">
  import { onMount, type Snippet } from 'svelte'
  import { X } from '@lucide/svelte'

  let { title, close, busy = false, children }: {
    title: string; close: () => void; busy?: boolean; children: Snippet
  } = $props()
  let dialog: HTMLDialogElement
  onMount(() => {
    dialog.showModal()
    return () => dialog.close()
  })
</script>

<dialog bind:this={dialog} aria-label={title} class="w-[min(480px,94vw)] max-h-[90dvh] rounded-2xl shadow-xl" oncancel={event => {
  event.preventDefault()
  if (!busy) close()
}}>
  <div class="panel-head">
    <h2>{title}</h2>
    <button class="icon-btn -mr-1" aria-label="Close" onclick={close} disabled={busy}><X /></button>
  </div>
  <div class="pad">{@render children()}</div>
</dialog>
