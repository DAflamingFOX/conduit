import { api, app, message } from './api.svelte'

export const pageSize = 50

export class Page<T> {
  query = $state('')
  number = $state(1)
  items = $state.raw<T[]>([])
  total = $state(0)
  loading = $state(false)
  error = $state('')
  reload = $state(0)

  constructor(endpoint: () => string, fingerprint: () => string) {
    // Progress reports should not refetch the file index or job history.
    const path = $derived(endpoint())
    const signature = $derived(fingerprint())
    let previous = ''
    let search = ''
    $effect(() => {
      if (!path) {
        previous = ''
        this.items = []
        this.total = 0
        this.loading = false
        return
      }
      const url = `${path}${path.includes('?') ? '&' : '?'}page=${this.number}&limit=${pageSize}&q=${encodeURIComponent(this.query)}`
      void signature
      void app.revision
      void this.reload
      const controller = new AbortController()
      const delay = search === this.query ? 0 : 220
      search = this.query
      if (url !== previous) {
        this.items = []
        this.total = 0
      }
      previous = url
      this.loading = true
      this.error = ''
      const timer = window.setTimeout(async () => {
        try {
          const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(15000)])
          const result = await api<{ items: T[]; total: number }>(url, undefined, 'GET', signal)
          if (controller.signal.aborted) return
          const last = Math.max(1, Math.ceil(result.total / pageSize))
          if (this.number > last) this.number = last
          else {
            this.items = result.items
            this.total = result.total
          }
        } catch (error) {
          if (!controller.signal.aborted) this.error = message(error)
        } finally {
          if (!controller.signal.aborted) this.loading = false
        }
      }, delay)
      return () => {
        clearTimeout(timer)
        controller.abort()
      }
    })
  }

  search(text: string) {
    this.number = 1
    this.query = text
  }
}
