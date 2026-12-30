<script lang="ts">
  import { untrack } from 'svelte'
  import { SvelteMap, SvelteSet } from 'svelte/reactivity'
  import {
    ChevronDown, ChevronRight, File, Folder, FolderOpen, FolderPlus, ListPlus,
    Pencil, Plus, RefreshCw, SearchX, Trash2, X,
  } from '@lucide/svelte'
  import { action, api, app, message, notify } from './api.svelte'
  import { bytes, count, date, mediaPath } from './format'
  import type { IndexedFile, Library, Snapshot } from './types'
  import { Page } from './page.svelte'
  import PageBar from './PageBar.svelte'
  import Search from './Search.svelte'
  import Header from './Header.svelte'
  import Empty from './Empty.svelte'
  import Dialog from './Dialog.svelte'
  import Badge from './Badge.svelte'

  let { data, adding }: { data: Snapshot; adding: boolean } = $props()
  let name = $state('')
  let path = $state('')
  let extensions = $state('')
  let addError = $state('')
  let editing = $state<Library>()
  let editExtensions = $state('')
  let editError = $state('')
  let wasAdding = false
  const parsedExtensions = $derived(parseExtensions(extensions))
  const parsedEdit = $derived(parseExtensions(editExtensions))
  let libraryId = $state(0)
  let workflowId = $state(0)
  let queued = $state(0)
  let failures = $state<string[]>([])
  const selected = new SvelteMap<number, IndexedFile>()
  const expanded = new SvelteSet<number>()
  const filter = $derived(data.libraries.find(library => library.id === libraryId))
  const page = new Page<IndexedFile>(
    () => data.libraries.length ? `/files?libraryId=${filter?.id ?? 0}` : '',
    () => (filter ? [filter] : data.libraries).map(l => `${l.id}:${l.fileCount}:${l.lastScan}:${l.scanning}`).join(';'),
  )
  const all = $derived(page.items.length > 0 && page.items.every(file => selected.has(file.id)))
  const some = $derived(page.items.some(file => selected.has(file.id)))
  const workflows = $derived(data.workflows.filter(workflow => !workflow.libraryId ||
    Array.from(selected.values()).every(file => file.libraryId === workflow.libraryId)))
  const busy = $derived(app.pending.has('queue-files'))
  const saving = $derived(app.pending.has('add-library'))
  const savingTypes = $derived(app.pending.has('library-types'))

  function parseExtensions(value: string) {
    return value.split(/[\s,]+/).map(token => token.trim()).filter(Boolean)
      .map(token => token.startsWith('.') ? token.slice(1) : token).filter(Boolean)
  }

  $effect(() => {
    if (adding && !wasAdding) {
      name = path = addError = ''
      extensions = untrack(() => data.defaultExtensions.join(', '))
    }
    wasAdding = adding
  })

  function browse(id: number) {
    libraryId = id
    page.search('')
    selected.clear()
    expanded.clear()
    failures = []
  }

  function closeAdd() {
    location.hash = 'libraries'
    name = path = extensions = addError = ''
  }

  async function add(event: SubmitEvent) {
    event.preventDefault()
    if (!parsedExtensions.length) {
      addError = 'Enter at least one file extension.'
      return
    }
    addError = ''
    await action('add-library', async () => {
      const library = await api<Library>('/libraries', { name: name.trim(), path: path.trim(), extensions: parsedExtensions })
      browse(library.id)
      closeAdd()
    }, 'Library added.', text => addError = text)
  }

  function edit(library: Library) {
    editing = library
    editExtensions = library.extensions.join(', ')
    editError = ''
  }

  function closeEdit() {
    editing = undefined
    editError = ''
  }

  async function saveExtensions(event: SubmitEvent) {
    event.preventDefault()
    const library = editing
    if (!library) return
    if (!parsedEdit.length) {
      editError = 'Enter at least one file extension.'
      return
    }
    editError = ''
    await action('library-types', async () => {
      await api<Library>(`/libraries/${library.id}`, { extensions: parsedEdit }, 'PUT')
      closeEdit()
    }, 'File types saved. Scan the library to apply.', text => editError = text)
  }

  function scan(id: number) {
    return action(`scan:${id}`, () => api(`/libraries/${id}/scan`, {}), 'Library scan started.')
  }

  function remove(library: Library) {
    app.confirm = {
      title: 'Remove library?', description: `Remove “${library.name}” from the index? Files on disk and job history will not be deleted.`,
      label: 'Remove library', path: `/libraries/${library.id}`, method: 'DELETE', success: 'Library removed.',
    }
  }

  async function enqueue() {
    const total = selected.size
    failures = []
    queued = 0
    await action('queue-files', async () => {
      // Submit in selection order and keep rejected files selected for correction.
      for (const file of selected.values()) {
        try {
          await api(`/jobs`, { fileId: file.id, workflowId })
          selected.delete(file.id)
          queued++
        } catch (error) {
          failures.push(`${file.path}: ${message(error)}`)
          if (error instanceof TypeError || error instanceof DOMException) break
        }
      }
      notify(`${queued} of ${total} ${total === 1 ? 'file' : 'files'} queued.`, !!failures.length)
    }, '')
  }
</script>

<Header title="Libraries" subtitle="Index folders and select files to process.">
  <a class="btn primary" href="#libraries/new"><Plus />Add library</a>
</Header>

{#if !data.libraries.length}
  <section class="panel">
    <Empty icon={FolderPlus} title="Add your first library" text="Choose a folder mounted under /media, then scan it to discover files and their metadata.">
      <a class="btn" href="#libraries/new"><FolderPlus />Choose a folder</a>
    </Empty>
  </section>
{:else}
  <div class="stack">
    <section class="panel">
      <div class="panel-head"><h2>Library folders <span class="tag ml-1">{data.libraries.length}</span></h2>
        <span class="hint">{count(data.stats.files)} indexed · {bytes(data.stats.bytes)}</span>
      </div>
      <div class="divide-y divide-line">
        {#each data.libraries as library (library.id)}
          {const scanning = $derived(library.scanning || app.pending.has(`scan:${library.id}`))}
          <div class="px-4 py-4 sm:px-5">
            <div class="flex flex-wrap items-center gap-3">
              <button class="row min-w-0 flex-[1_1_180px] gap-3 text-left hover:text-accent" disabled={busy} onclick={() => browse(library.id)}>
                <span class="tile">{#if filter?.id === library.id}<FolderOpen size={20} />{:else}<Folder size={20} />{/if}</span>
                <span class="min-w-0 break-path">
                  <strong>{library.name}</strong>
                  <span class="hint block">{mediaPath(library.path)}</span>
                  <span class="hint block break-path" title={library.extensions.join(', ')}>
                    File types ({library.extensions.length}): {library.extensions.slice(0, 8).join(', ')}{#if library.extensions.length > 8} +{library.extensions.length - 8} more{/if}
                  </span>
                  <span class="hint block">Changes take effect on the next scan.</span>
                </span>
              </button>
              <div class="min-w-40 flex-1 text-[13px]">
                {#if scanning}<Badge status="scanning" />{:else}{count(library.fileCount)} {library.fileCount === 1 ? 'file' : 'files'}{/if}
                <p class="hint">{library.lastScan ? `Scanned ${date(library.lastScan)}` : 'Not scanned yet'}</p>
              </div>
              <div class="actions">
                <button class="btn small" onclick={() => browse(library.id)} disabled={busy}>Browse</button>
                <button class="icon-btn" aria-label="Edit file types for {library.name}" title="Edit file types" disabled={scanning || busy} onclick={() => edit(library)}><Pencil /></button>
                <button class="btn small" disabled={scanning} onclick={() => scan(library.id)}><RefreshCw class={scanning ? 'animate-spin' : ''} />Scan</button>
                <button class="icon-btn danger" aria-label="Remove {library.name}" title="Remove library" disabled={scanning || busy} onclick={() => remove(library)}><Trash2 /></button>
              </div>
            </div>
            {#if library.error}<p class="error mt-3">{library.error}</p>{/if}
            {#if library.error?.startsWith('Library became empty;')}
              <button class="btn small danger mt-3" disabled={scanning} onclick={() => app.confirm = {
                title: 'Accept an empty library?',
                description: `Verify that ${mediaPath(library.path)} is mounted and intentionally empty. If this new scan finds no files, all ${count(library.fileCount)} indexed files in “${library.name}” will be marked missing.`,
                label: 'Scan and accept empty', path: `/libraries/${library.id}/scan`, body: { confirmEmpty: true }, success: 'Library scan started.',
              }}>Confirm empty scan</button>
            {/if}
          </div>
        {/each}
      </div>
    </section>

    <section class="panel">
      <div class="panel-head">
        <h2>Files <span class="tag ml-1">{count(page.total)}</span></h2>
        <div class="flex w-full flex-wrap gap-2 sm:w-auto sm:flex-nowrap">
          <select class="sm:w-48" aria-label="Filter by library" value={filter?.id ?? 0} disabled={busy} onchange={event => browse(Number(event.currentTarget.value))}>
            <option value={0}>All libraries</option>
            {#each data.libraries as library}<option value={library.id}>{library.name}</option>{/each}
          </select>
          <Search {page} label="Search file paths" />
        </div>
      </div>
      {#if selected.size || busy}
        <div class="sticky top-16 z-10 flex flex-wrap items-center gap-3 border-b border-teal-100 bg-teal-50 px-4 py-3 sm:px-5 lg:top-0">
          <div class="row mr-auto font-medium text-accent">
            {count(selected.size)} selected
            <button class="icon-btn" aria-label="Clear selection" disabled={busy} onclick={() => { selected.clear(); failures = [] }}><X /></button>
          </div>
          {#if workflows.length}
            <select aria-label="Workflow to queue" class="sm:max-w-56" bind:value={workflowId} disabled={busy}>
              <option value={0}>Choose a workflow</option>
              {#each workflows as workflow}<option value={workflow.id}>{workflow.name} · v{workflow.version}</option>{/each}
            </select>
            <button class="btn primary" disabled={busy || !workflows.some(w => w.id === workflowId)} onclick={enqueue}>
              <ListPlus />{busy ? `Queuing… (${queued})` : 'Queue files'}
            </button>
          {:else}
            <span class="hint">No workflow covers this selection.</span><a class="link" href="#workflows/new">Create workflow</a>
          {/if}
        </div>
      {/if}
      {#if failures.length}
        <div class="error m-4 justify-between" role="alert">
          <div><strong>Could not queue these files</strong>{#each failures as failure}<p>{failure}</p>{/each}</div>
          <button class="icon-btn danger" aria-label="Dismiss queue errors" onclick={() => failures = []}><X /></button>
        </div>
      {/if}
      {#if page.items.length}
        <table class="table-fixed">
          <thead><tr>
            <th class="w-10 sm:w-14"><input type="checkbox" aria-label="Select all files on this page" disabled={busy} checked={all} indeterminate={some && !all} onchange={event => {
              for (const file of page.items) {
                if (event.currentTarget.checked) selected.set(file.id, file)
                else selected.delete(file.id)
              }
            }} /></th>
            <th>File path</th><th class="hidden w-1/5 sm:table-cell">Library</th><th class="w-22 text-right sm:w-28">Size</th><th class="hidden w-52 lg:table-cell">Modified</th>
          </tr></thead>
          <tbody>
            {#each page.items as file (file.id)}
              {const open = $derived(expanded.has(file.id))}
              {const library = $derived(data.libraries.find(l => l.id === file.libraryId))}
              <tr class={['hover:bg-slate-50', selected.has(file.id) && 'bg-teal-50']}>
                <td><input type="checkbox" aria-label="Select {file.path}" checked={selected.has(file.id)} disabled={busy} onchange={event => {
                  if (event.currentTarget.checked) selected.set(file.id, file)
                  else selected.delete(file.id)
                }} /></td>
                <td>
                  <button class="row w-full gap-1.5 text-left font-medium hover:text-accent" aria-expanded={open} title="Toggle metadata" onclick={() => open ? expanded.delete(file.id) : expanded.add(file.id)}>
                    {#if open}<ChevronDown size={15} />{:else}<ChevronRight size={15} />{/if}
                    <File class="hidden text-muted md:block" size={15} /><span class="min-w-0 break-path">{file.path}</span>
                  </button>
                </td>
                <td class="hidden break-path sm:table-cell">{library?.name}</td>
                <td class="text-right">{bytes(file.size)}</td>
                <td class="hidden text-muted lg:table-cell">{date(file.modified)}</td>
              </tr>
              {#if open}
                <tr><td colspan="5" class="bg-slate-50">
                  <h3 class="mb-3">File metadata</h3>
                  <dl class="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-x-4 gap-y-2 break-path sm:grid-cols-[180px_1fr]">
                    <dt class="text-muted">Library</dt><dd>{library?.name}</dd>
                    <dt class="text-muted">Modified</dt><dd>{date(file.modified)}</dd>
                    {#each Object.entries(file.metadata) as [key, value]}<dt class="text-muted">{key}</dt><dd>{value}</dd>{/each}
                  </dl>
                </td></tr>
              {/if}
            {/each}
          </tbody>
        </table>
      {:else if !page.loading && !page.error}
        {#if page.query}<Empty icon={SearchX} title="No matching files" text="Try a different filename or path." />
        {:else}<Empty icon={FolderOpen} title="No files indexed" text="Scan a library folder above to discover its files." />{/if}
      {/if}
      <PageBar {page} />
    </section>
  </div>
{/if}

{#if adding}
  <Dialog title="Add library" close={closeAdd} busy={saving}>
    <form class="stack" onsubmit={add}>
      <label>Library name<input required maxlength="100" placeholder="Films" bind:value={name} /></label>
      <label>Folder path<input required placeholder="films" bind:value={path} spellcheck="false" />
        <span class="hint">Relative to <code>/media</code>. Use <code>.</code> to index the entire mount.</span>
      </label>
      <label>File extensions<input required placeholder="mkv, mp4, mp3" bind:value={extensions} spellcheck="false" />
        <span class="hint">Comma or space separated. Changes take effect on the next scan.</span>
      </label>
      {#if addError}<p role="alert" class="error">{addError}</p>{/if}
      <div class="actions">
        <button class="btn" type="button" disabled={saving} onclick={closeAdd}>Cancel</button>
        <button class="btn primary" disabled={saving || !name.trim() || !path.trim() || !parsedExtensions.length}>{saving ? 'Adding…' : 'Add library'}</button>
      </div>
    </form>
  </Dialog>
{/if}

{#if editing}
  <Dialog title="Edit file types" close={closeEdit} busy={savingTypes}>
    <form class="stack" onsubmit={saveExtensions}>
      <p class="break-path">Library: <strong>{editing.name}</strong></p>
      <label>File extensions<input required placeholder="mkv, mp4, mp3" bind:value={editExtensions} spellcheck="false" />
        <span class="hint">Comma or space separated. Changes take effect on the next scan.</span>
      </label>
      {#if editError}<p role="alert" class="error">{editError}</p>{/if}
      <div class="actions">
        <button class="btn" type="button" disabled={savingTypes} onclick={closeEdit}>Cancel</button>
        <button class="btn primary" disabled={savingTypes || !parsedEdit.length}>{savingTypes ? 'Saving…' : 'Save file types'}</button>
      </div>
    </form>
  </Dialog>
{/if}
