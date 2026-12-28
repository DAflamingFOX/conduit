<script lang="ts">
  import { Clock3, RotateCcw, Save, ShieldCheck } from '@lucide/svelte'
  import { action, api, app } from './api.svelte'
  import type { Settings } from './types'
  import Header from './Header.svelte'

  let { settings }: { settings: Settings } = $props()
  const busy = $derived(app.pending.has('settings'))
  let draft = $derived({ scanInterval: settings.scanInterval, maxAttempts: settings.maxAttempts })
  let edited = $state<{ scanInterval: number; maxAttempts: number }>()
  let error = $state('')
  const values = $derived(edited ?? draft)

  async function save(event: SubmitEvent) {
    event.preventDefault()
    error = ''
    const saved = await action('settings', () => api('/settings', values, 'PUT'), 'Settings saved.', text => error = text)
    if (saved) {
      draft = values
      edited = undefined
    }
  }
</script>

<Header title="Settings" subtitle="Configure library scanning and job recovery for this server." />
<div class="stack max-w-4xl">
  <form class="panel" onsubmit={save}>
    <div class="panel-head"><h2>Processing defaults</h2></div>
    <fieldset disabled={busy} class="divide-y divide-line">
      <div class="pad grid gap-4 sm:grid-cols-[1fr_180px] sm:items-center">
        <div>
          <h3 class="row"><Clock3 size={17} class="text-muted" />Library scan interval</h3>
          <p class="hint mt-2 max-w-md" id="scan-help">Scan every 1–10,080 minutes. Set to 0 to disable periodic scans. Manual scans are always available.</p>
        </div>
        <label>Minutes<input type="number" required min="0" max="10080" step="1" aria-describedby="scan-help" value={values.scanInterval} oninput={event => edited = { ...values, scanInterval: event.currentTarget.valueAsNumber }} /></label>
      </div>
      <div class="pad grid gap-4 sm:grid-cols-[1fr_180px] sm:items-center">
        <div>
          <h3 class="row"><RotateCcw size={17} class="text-muted" />Automatic recovery</h3>
          <p class="hint mt-2 max-w-md" id="attempt-help">Limit attempts when a worker stops responding. Choose 1 to prevent automatic reassignment, or up to 10.</p>
        </div>
        <label>Maximum attempts<input type="number" required min="1" max="10" step="1" aria-describedby="attempt-help" value={values.maxAttempts} oninput={event => edited = { ...values, maxAttempts: event.currentTarget.valueAsNumber }} /></label>
      </div>
    </fieldset>
    {#if error}<p class="error mx-5 mb-4" role="alert">{error}</p>{/if}
    <div class="actions border-t border-line px-5 py-4">
      <button class="btn" type="button" disabled={busy || !edited} onclick={() => { edited = undefined; error = '' }}>Discard changes</button>
      <button class="btn primary" disabled={busy || !edited}><Save />{busy ? 'Saving…' : 'Save settings'}</button>
    </div>
  </form>
  <section class="panel pad">
    <div class="row flex-wrap justify-between"><h2 class="row"><ShieldCheck size={19} class="text-accent" />Source replacement</h2>
      <span class="tag">{settings.replacementEnabled ? 'Enabled' : 'Disabled'} · Server controlled</span>
    </div>
    <p class="mt-3 max-w-2xl text-sm text-slate-600">Outputs are saved to <code>/staging</code>. Originals are never replaced automatically.
      {#if settings.replacementEnabled}Confirm replacement for an eligible artifact in <a class="link" href="#history">History</a> to back up and replace its original.
      {:else}Replacement requires explicit opt-in on the server and cannot be enabled here.{/if}
    </p>
  </section>
</div>
