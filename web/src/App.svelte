<script lang="ts">
  import { onMount } from 'svelte'
  import {
    AlertCircle, CircleCheck, FolderClosed, History as HistoryIcon, LayoutDashboard, ListOrdered,
    LoaderCircle, Menu, Network, ScanSearch, Server, Settings2, SplitSquareHorizontal, Workflow as WorkflowIcon, X,
  } from '@lucide/svelte'
  import { action, api, app, connect, refresh } from './api.svelte'
  import mark from './conduit.svg'
  import Dialog from './Dialog.svelte'
  import Overview from './Overview.svelte'
  import Libraries from './Libraries.svelte'
  import Analysis from './Analysis.svelte'
  import Queue from './Queue.svelte'
  import Workers from './Workers.svelte'
  import Workflows from './Workflows.svelte'
  import History from './History.svelte'
  import Replacements from './Replacements.svelte'
  import Settings from './Settings.svelte'
  import Safety from './Safety.svelte'

  const pages = [
    { path: 'overview', name: 'Overview', icon: LayoutDashboard },
    { path: 'libraries', name: 'Libraries', icon: FolderClosed },
    { path: 'analysis', name: 'Analysis', icon: ScanSearch },
    { path: 'queue', name: 'Queue', icon: ListOrdered },
    { path: 'workers', name: 'Workers', icon: Server },
    { path: 'workflows', name: 'Workflows', icon: WorkflowIcon },
    { path: 'review', name: 'Review', icon: SplitSquareHorizontal },
    { path: 'history', name: 'History', icon: HistoryIcon },
    { path: 'settings', name: 'Settings', icon: Settings2 },
  ]
  let hash = $state(location.hash)
  let [path, section] = $derived(hash.replace(/^#\/?/, '').split('/'))
  let page = $derived(pages.find(item => item.path === path) ?? pages[0])
  let menu: HTMLDialogElement
  let main: HTMLElement
  let confirmError = $state('')

  function navigate() {
    menu.close()
    hash = location.hash
    main.focus({ preventScroll: true })
    window.scrollTo(0, 0)
  }

  function dismiss() {
    app.confirm = undefined
    confirmError = ''
  }

  async function confirm() {
    const request = app.confirm!
    const ok = await action('confirm', () => api(request.path, request.method ? undefined : request.body ?? {},
      request.method), request.success, text => confirmError = text)
    if (ok) {
      app.revision++
      dismiss()
    }
  }

  onMount(connect)
</script>

<svelte:head><title>{page.name} · Conduit</title></svelte:head>
<svelte:window onhashchange={navigate} onresize={() => { if (innerWidth >= 1024) menu.close() }} />

{#snippet brand()}
  <a href="#overview" class="row text-[23px] font-[670] tracking-[-.045em] text-white" onclick={() => menu.close()}>
    <img src={mark} class="w-8" alt="" /> Conduit
  </a>
{/snippet}

{#snippet rail(mobile: boolean)}
  <div class="relative flex h-full flex-col overflow-y-auto bg-rail px-4 text-slate-300">
    <div class="row mt-7 mb-10 justify-between px-3">
      {@render brand()}
      {#if mobile}<button class="icon-btn text-white hover:!bg-white/10 hover:!text-white" aria-label="Close navigation" onclick={() => menu.close()}><X /></button>{/if}
    </div>
    <nav class="relative z-10 flex flex-col gap-1.5" aria-label="Main">
      {#each pages as item, index}
        {#if index === 0 || item.path === 'settings'}
          <p class={['mb-1.5 px-3 text-[10.5px] font-semibold tracking-[.14em] text-slate-400 uppercase', index !== 0 && 'mt-6']}>{index === 0 ? 'Workspace' : 'System'}</p>
        {/if}
        <a href="#{item.path}" aria-current={page === item ? 'page' : undefined} onclick={() => menu.close()}
          class="row gap-3.5 rounded-lg px-3 py-3 font-medium hover:bg-white/5 hover:text-white aria-[current=page]:bg-[#1b3d45] aria-[current=page]:font-semibold aria-[current=page]:text-mint">
          <item.icon size={19} strokeWidth={1.8} />{item.name}
          {#if item.path === 'queue' && app.data?.jobs.length}
            <span class="ml-auto rounded-md bg-white/10 px-2 py-0.5 text-xs">{app.data.jobs.length}</span>
          {:else if item.path === 'review' && app.data}
            <span class="ml-auto rounded-md bg-white/10 px-2 py-0.5 text-xs">{app.data.pendingReplacements}</span>
          {/if}
        </a>
      {/each}
    </nav>
    <div class="relative mt-auto h-36 shrink overflow-hidden" aria-hidden="true">
      <svg viewBox="0 0 230 150" preserveAspectRatio="none" class="absolute -inset-x-4 bottom-0 h-36 w-[calc(100%+2rem)] text-mint/10" fill="none" stroke="currentColor">
        {#each Array(13) as _, i}
          <path d="M-5 {26 + i * 8} C70 {20 + i * 6} 97 {182 - i * 9} 235 {35 - i * 2}" />
        {/each}
      </svg>
    </div>
    <div class="row gap-3 border-t border-white/10 px-2 py-6">
      <span class="relative grid size-9 place-items-center rounded-lg bg-white/7 text-slate-300">
        <Network size={18} />
        <span class="absolute -right-0.5 -bottom-0.5 size-3 rounded-full border-2 border-rail {app.connected && !app.error ? 'bg-mint' : 'bg-amber-300'}"></span>
      </span>
      <div><p class="text-[13px] font-semibold text-slate-100">Conduit server</p>
        <p class="text-xs text-slate-400">{app.error ? 'Unavailable' : app.connected ? 'Connected' : app.data ? 'Reconnecting' : 'Connecting'}</p>
      </div>
    </div>
  </div>
{/snippet}

<a href="#content" class="sr-only focus:not-sr-only focus:absolute focus:z-50 focus:bg-white focus:p-3" onclick={event => { event.preventDefault(); main.focus() }}>Skip to content</a>
<aside class="fixed inset-y-0 left-0 hidden w-[226px] lg:block xl:w-[244px]">{@render rail(false)}</aside>
<div class="row sticky top-0 z-20 justify-between bg-rail px-5 py-3 lg:hidden">
  {@render brand()}
  <button class="rounded-lg p-2 text-white hover:bg-white/10" aria-label="Open navigation" onclick={() => menu.showModal()}><Menu /></button>
</div>
<dialog bind:this={menu} aria-label="Navigation" class="m-0 h-dvh max-h-none w-68 bg-rail">{@render rail(true)}</dialog>

<div class="lg:ml-[226px] xl:ml-[244px]">
  <main id="content" bind:this={main} tabindex="-1" class="mx-auto max-w-[1540px] px-4 pt-6 pb-16 outline-none sm:px-7 sm:pt-9 xl:px-10 2xl:px-14">
    {#if app.denied}
      <section class="panel pad mt-12" role="alert">
        <h1>Proxy access required</h1>
        <p class="my-4">Sign in through the authorized proxy, then reconnect to Conduit.</p>
        <button class="btn primary" onclick={() => location.reload()}>Reconnect</button>
      </section>
    {:else if app.error}
      <div class="error mb-5 items-center" role="alert"><AlertCircle size={18} />
        <div class="grow">Could not refresh server data. {app.error} {app.data ? 'Showing the last snapshot.' : ''}</div>
        <button class="btn small" onclick={() => refresh(true, 0)} disabled={app.refreshing}>Retry</button>
      </div>
    {:else if app.data && !app.connected}
      <div role="status" class="notice mb-5">Live connection interrupted. Refreshing every 10 seconds while we reconnect.</div>
    {/if}
    {#if app.data}
      {const data = $derived(app.data)}
      <Safety {data} page={page.path} history={page.path === 'settings' && section === 'safety'} />
      {#if data.attentionCount}
        <p class="error mb-5 flex-wrap">{data.attentionCount} file changes need attention.
          <a href="#history/attention" class="link">Inspect changes</a>
        </p>
      {/if}
      {#if page.path === 'libraries'}<Libraries {data} adding={section === 'new'} />
      {:else if page.path === 'analysis'}
        {#key section}<Analysis {data} {section} />{/key}
      {:else if page.path === 'queue'}<Queue {data} />
      {:else if page.path === 'workers'}<Workers {data} />
      {:else if page.path === 'workflows'}<Workflows {data} {section} />
      {:else if page.path === 'review'}<Replacements {data} {section} />
      {:else if page.path === 'history'}
        {#key section}<History {data} {section} />{/key}
      {:else if page.path === 'settings'}
        {#if section !== 'safety'}<Settings settings={data.settings} safety={data.safety} />{/if}
      {:else}<Overview {data} />{/if}
    {:else if !app.error && !app.denied}
      <div role="status" class="row mt-32 justify-center text-muted"><LoaderCircle class="animate-spin" size={22} />Connecting to Conduit…</div>
    {/if}
  </main>
</div>

{#if app.toast}
  <div role={app.toast.error ? 'alert' : 'status'} class="row fixed right-4 bottom-5 z-30 max-w-[min(460px,calc(100vw-2rem))] gap-3 rounded-xl bg-rail py-3 pr-2 pl-4 text-sm text-white shadow-lg">
    {#if app.toast.error}<AlertCircle class="text-rose-300" size={19} />{:else}<CircleCheck class="text-mint" size={19} />{/if}
    <span class="break-path">{app.toast.text}</span>
    <button class="icon-btn text-slate-300 hover:!bg-white/10 hover:!text-white" aria-label="Dismiss message" onclick={() => app.toast = undefined}><X /></button>
  </div>
{/if}

{#if app.confirm}
  {const busy = $derived(app.pending.has('confirm'))}
  <Dialog title={app.confirm.title} close={dismiss} {busy}>
    <p class="break-path">{app.confirm.description}</p>
    {#if confirmError}<p role="alert" class="error mt-4">{confirmError}</p>{/if}
    <div class="actions mt-6">
      <button class="btn" onclick={dismiss} disabled={busy}>Go back</button>
      <button class="btn destructive" disabled={busy} onclick={confirm}>{busy ? 'Working…' : app.confirm.label}</button>
    </div>
  </Dialog>
{/if}
