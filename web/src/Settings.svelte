<script lang="ts">
  import { Clock3, RotateCcw, Save, ShieldCheck } from '@lucide/svelte'
  import { action, api, app } from './api.svelte'
  import type { Settings, SafetySettings } from './types'
  import Header from './Header.svelte'
  import Dialog from './Dialog.svelte'
  import { count, date } from './format'

  let { settings, safety }: { settings: Settings; safety: SafetySettings } = $props()
  const fields = [
    ['freePercent', 'Minimum free space (%)', 1, 90, 'Keep this share of each writable volume free.'],
    ['cacheFloorGB', 'Cache floor (decimal GB)', 0, 10000, 'Cache keeps the greater of this floor and the percentage above.'],
    ['failureLimit', 'Consecutive failures', 1, 20, 'Hold a worker after processor failures or expiries, or a workflow version after validation rejections.'],
    ['rejectionPercent', 'Rejection threshold (%)', 1, 100, 'Hold a workflow version at this rejection rate over its last 20 validation decisions.'],
    ['failedRetentionDays', 'Failed output retention (days)', 1, 365, 'Retire rejected candidates only. Successful outputs are not automatically removed.'],
    ['dailyReplacements', 'Replacement limit per 24 hours', 1, 1000, 'Limit installations, not restores.'],
    ['backupDays', 'Minimum backup retention (days)', 1, 3650, 'Keep originals for at least this long.'],
  ] as const
  let changes = $state<SafetySettings>()
  let safetyError = $state('')
  let policy = $derived(changes ?? safety)
  const saving = $derived(app.pending.has('safety'))

  let purge = $state<{ count: number; cutoff: number }>()
  async function saveSafety(event: SubmitEvent) {
    event.preventDefault()
    safetyError = ''
    if (policy.autoPurgeBackups && (!safety.autoPurgeBackups || policy.backupDays < safety.backupDays)) {
      await action('safety', async () => {
        purge = await api(`/changes/purge-preview?backupDays=${policy.backupDays}`)
      }, '', text => safetyError = text)
      return
    }
    await commitPolicy()
  }

  async function commitPolicy() {
    purge = undefined
    const saved = await action('safety', () => api('/safety', policy, 'PUT'), 'Safety settings saved.', text => safetyError = text)
    if (saved) changes = undefined
  }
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
  <form class="panel" onsubmit={saveSafety}>
    <div class="panel-head"><h2>Safety limits</h2>
      <div class="row flex-wrap gap-4">
        <a class="link" href="#settings/safety">Server drain &amp; safety events</a>
        <a class="link" href="#changes">Changes &amp; backups</a>
      </div>
    </div>
    <fieldset class="grid min-w-0 gap-5 p-5 sm:grid-cols-2" disabled={saving}>
      {#each fields as [key, label, min, max, help]}
        <div>
          <label>{label}<input type="number" required {min} {max} step="1" aria-describedby={key} value={policy[key]}
            oninput={event => changes = { ...policy, [key]: event.currentTarget.valueAsNumber }} /></label>
          <p class="hint mt-1" id={key}>{help}</p>
        </div>
      {/each}
      <div>
        <label class="row"><input type="checkbox" disabled={!settings.replacementEnabled && !policy.autoPurgeBackups}
          checked={policy.autoPurgeBackups} onchange={event => changes = { ...policy, autoPurgeBackups: event.currentTarget.checked }} />Automatically purge backups</label>
        <p class="hint mt-1">Permanently deletes eligible originals after retention without further review. Requires verified storage and replacement enabled.</p>
      </div>
    </fieldset>
    {#if safetyError}<p class="error mx-5 mb-4" role="alert">{safetyError}</p>{/if}
    <div class="actions border-t border-line px-5 py-4">
      <button class="btn" type="button" disabled={saving || !changes} onclick={() => { changes = undefined; safetyError = '' }}>Discard changes</button>
      <button class="btn primary" disabled={saving || !changes}><Save />{saving ? 'Saving…' : 'Save safety limits'}</button>
    </div>
  </form>
  <section class="panel pad">
    <div class="row flex-wrap justify-between"><h2 class="row"><ShieldCheck size={19} class="text-accent" />Source replacement</h2>
      <span class="tag">{settings.replacementEnabled ? 'Enabled' : 'Disabled'} · Server controlled</span>
    </div>
    <p class="mt-3 max-w-2xl text-sm text-slate-600">Outputs are saved to <code>/staging</code>. Originals are never replaced automatically.
      {#if settings.replacementEnabled}Compare each eligible result in <a class="link" href="#review">Review</a> before confirming replacement.
      {:else}Replacement requires explicit opt-in on the server and cannot be enabled here.{/if}
    </p>
  </section>
</div>

{#if purge}
  <Dialog title="Allow automatic backup deletion?" close={() => purge = undefined}>
    <div class="stack">
      <p>Conduit will permanently delete eligible original backups without asking again. This removes the option to restore those files.</p>
      <p>Current candidates: <strong>{count(purge.count)}</strong>. Cutoff: {date(purge.cutoff)} ({policy.backupDays} days). Existing retention deadlines cannot be shortened. More files may qualify later.</p>
      <div class="actions">
        <button class="btn" onclick={() => purge = undefined}>Cancel</button>
        <button class="btn danger" onclick={commitPolicy}>Allow automatic deletion</button>
      </div>
    </div>
  </Dialog>
{/if}
