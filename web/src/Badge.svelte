<script lang="ts">
  let { status }: { status: string } = $props()
  const colors: Record<string, string> = {
    running: 'bg-blue-50 text-blue-700', scanning: 'bg-blue-50 text-blue-700',
    succeeded: 'bg-emerald-50 text-emerald-800', online: 'bg-emerald-50 text-emerald-800',
    failed: 'bg-rose-50 text-rose-700', expired: 'bg-rose-50 text-rose-700',
    paused: 'bg-amber-50 text-amber-800', queued: 'bg-amber-50 text-amber-800',
  }
</script>

<span class="tag rounded-full px-2.5 capitalize {colors[status] ?? ''}"><span class="size-1.5 rounded-full bg-current"></span>{status}</span>
