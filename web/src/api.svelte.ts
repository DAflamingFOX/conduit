import { SvelteSet } from 'svelte/reactivity'
import type { Snapshot } from './types'

export async function api<T = unknown>(path: string, body?: object, method = body ? 'POST' : 'GET', signal: AbortSignal | null = AbortSignal.timeout(30000)): Promise<T> {
  const access = session.signal
  const response = await fetch(`/api${path}`, {
    method,
    signal: signal ? AbortSignal.any([access, signal]) : access,
    ...(body && { body: JSON.stringify(body), headers: { 'Content-Type': 'application/json' } }),
  })
  if (!response.ok) {
    // Disabled file changes can also return 403. Check console access separately.
    if (response.status === 401 || response.status === 403) {
      if (response.status === 401 || path === '/state') {
        deny()
        access.throwIfAborted()
      } else {
        await api('/state')
      }
    }
    const detail = await response.json().catch(() => null)
    throw new Error(detail?.error || `Server request failed (${response.status})`)
  }
  const result = await response.json()
  access.throwIfAborted()
  return result
}

export function message(error: unknown) {
  return error instanceof Error ? error.message : String(error)
}

interface Confirmation {
  title: string
  description: string
  label: string
  path: string
  method?: 'DELETE'
  body?: object
  success: string
}

class ConsoleState {
  data = $state.raw<Snapshot>()
  denied = $state(false)
  connected = $state(false)
  refreshing = $state(false)
  error = $state('')
  revision = $state(0)
  toast = $state<{ text: string; error: boolean }>()
  confirm = $state<Confirmation>()
  pending = new SvelteSet<string>()
}

export const app = new ConsoleState()
let dismissTimer: number
const session = new AbortController()

function deny() {
  session.abort()
  app.denied = true
  app.connected = false
  app.data = undefined
  app.confirm = undefined
  app.toast = undefined
  app.error = ''
  app.pending.clear()
}

export function notify(text: string, error = false) {
  if (session.signal.aborted) return
  clearTimeout(dismissTimer)
  app.toast = { text, error }
  if (!error) dismissTimer = window.setTimeout(() => app.toast = undefined, 4500)
}

// Only one snapshot request can be in flight. Changes during that request
// schedule one trailing read, including when multiple workers report at once.
let timer: number | undefined
let dirty = false
let refreshLists = false

export function refresh(all = true, delay = 150) {
  if (session.signal.aborted) return
  dirty = true
  refreshLists ||= all
  if (app.refreshing || (timer !== undefined && delay)) return
  clearTimeout(timer)
  timer = window.setTimeout(async () => {
    timer = undefined
    app.refreshing = true
    dirty = false
    const full = refreshLists
    refreshLists = false
    try {
      const snapshot = await api<Snapshot>('/state', undefined, 'GET', AbortSignal.timeout(12000))
      if (session.signal.aborted) return
      app.data = snapshot
      app.error = ''
      if (full) app.revision++
    } catch (error) {
      if (session.signal.aborted) return
      app.error = message(error)
      refreshLists ||= full
    } finally {
      app.refreshing = false
      if (dirty) refresh(false)
    }
  }, delay)
}

export function connect() {
  const events = new EventSource('/api/events')
  events.onopen = () => {
    app.connected = true
    refresh(true, 0)
  }
  events.onmessage = () => refresh(false, 350)
  events.onerror = () => {
    app.connected = false
    // EventSource hides HTTP status. Recheck access when the stream closes.
    refresh(false, 0)
  }
  // Load even if a proxy blocks the event stream, then fall back to polling.
  refresh(true, 250)
  const fallback = window.setInterval(() => {
    if (!app.connected || app.error) refresh()
  }, 10000)
  function disconnect() {
    clearInterval(fallback)
    clearTimeout(timer)
    clearTimeout(dismissTimer)
    events.close()
  }
  session.signal.addEventListener('abort', disconnect, { once: true })
  return disconnect
}

export async function action(key: string, run: () => Promise<unknown>, success: string, onError?: (text: string) => void) {
  if (app.pending.has(key)) return false
  app.pending.add(key)
  try {
    await run()
    if (success) notify(success)
    refresh(false)
    return true
  } catch (error) {
    if (onError) onError(message(error))
    else notify(message(error), true)
    refresh(false)
    return false
  } finally {
    app.pending.delete(key)
  }
}

export function cancelJob(id: number, path: string) {
  app.confirm = {
    title: 'Cancel job?', description: `Stop processing “${path}”? Any unfinished output will be discarded.`,
    label: 'Cancel job', path: `/jobs/${id}/cancel`, success: 'Job cancelled.',
  }
}

export function retryJob(id: number) {
  return action(`job:${id}`, () => api(`/jobs/${id}/retry`, {}), 'Job returned to the queue.')
}
