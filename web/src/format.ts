import type { Processor, Worker } from './types'

const counts = new Intl.NumberFormat()
const dates = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export const count = (value: number) => counts.format(value)
export const percent = (score: number) => `${Number((score * 100).toFixed(6))}%`
export const date = (value: number) => value ? dates.format(value) : 'Never'
export const basename = (path: string) => path.split('/').pop() || path
export const mediaPath = (path: string) => path === '.' ? '/media' : `/media/${path}`
export const workerName = (workers: Worker[], id: string) => workers.find(w => w.id === id)?.name || id

export function bytes(value: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB', 'EB']
  let unit = 0
  while (value >= 1000 && unit < units.length - 1) {
    value /= 1000
    unit++
  }
  return `${Number(value.toFixed(1))} ${units[unit]}`
}

export function elapsed(ms?: number) {
  if (ms == null) return 'unknown'
  if (ms < 1000) return `${ms} ms`
  const seconds = Math.round(ms / 1000)
  if (seconds < 60) return `${seconds} s`
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return `${minutes} min ${seconds % 60} s`
  return `${count(Math.floor(minutes / 60))} h ${minutes % 60} min`
}

export function savings(value?: number) {
  if (value == null) return 'unknown'
  return value < 0 ? `−${bytes(-value)} (growth)` : bytes(value)
}

export const processors: Record<Processor, string> = {
  'file.copy': 'Copy file',
  'file.gzip': 'Compress with Gzip',
  'media.transcode': 'Transcode video',
  'media.thumbnail': 'Create thumbnail',
  'flow.branch': 'Branch',
  'media.video': 'Video profiles',
  'media.guard': 'Video safeguards',
  'media.size': 'Size check',
  'media.quality': 'Quality check',
  'media.adaptive': 'Adaptive CRF',
  'media.audio': 'Audio tracks',
  'media.stereo': 'Stereo mixes',
  'media.subtitles': 'Subtitles',
  'media.sample': 'Sample clip',
  'media.fallback': 'Encode fallback',
  'media.render': 'Mux & publish',
}

export function isProcessor(name: string): name is Processor {
  return Object.hasOwn(processors, name)
}

export function processorName(name: string) {
  return isProcessor(name) ? processors[name] : 'Unknown processor'
}
