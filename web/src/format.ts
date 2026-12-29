import type { Processor, Worker } from './types'

const counts = new Intl.NumberFormat()
const dates = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export const count = (value: number) => counts.format(value)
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
