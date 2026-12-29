import type { Step } from './types'

export interface VideoProfile {
  field: 'height' | 'width' | 'always'
  op?: 'gte' | 'lte' | 'eq'
  value?: number
  codec: 'copy' | 'libsvtav1' | 'libx264' | 'libx265'
  preset?: string
  crf?: number
  gop?: number
  depth?: number
  tune?: number
  grain?: number
  lookahead?: number
  parallelism?: number
}

export const codecs = { copy: 'Copy', libsvtav1: 'AV1', libx264: 'H.264', libx265: 'H.265' }
export const maxProfiles = 24

// Materialize the implicit copy fallback for editing only. An untouched step
// keeps its original config, including omitted keys and profile serialization.
export function readProfiles(raw?: string): VideoProfile[] | null {
  let rows: unknown
  try {
    rows = raw ? JSON.parse(raw) : []
  } catch {
    return null
  }
  if (!Array.isArray(rows) || rows.length > maxProfiles) return null
  if (!rows.length) return [{ field: 'always', codec: 'copy' }]
  for (const [index, row] of rows.entries()) {
    if (!row || !Object.hasOwn(codecs, row.codec)) return null
    if (index === rows.length - 1) {
      if (row.field !== 'always') return null
    } else if (!['height', 'width'].includes(row.field) || !['gte', 'lte', 'eq'].includes(row.op)) return null
  }
  return rows
}

export function videoSummary(rows: VideoProfile[] | null) {
  if (!rows) return 'Unreadable profiles · reset required'
  const fallback = codecs[rows[rows.length - 1].codec]
  if (rows.length === 1) return fallback === 'Copy' ? 'Copy primary video' : `Encode to ${fallback}`
  const actions = new Set<string>()
  for (let i = 0; i < rows.length - 1; i++) actions.add(codecs[rows[i].codec])
  return `${rows.length - 1} ${rows.length === 2 ? 'rule' : 'rules'}: ${[...actions].join(', ')} · Otherwise: ${fallback}`
}

export function audioSummary(config: Step['config']) {
  let audio = 'All audio'
  if (config.audioMode === 'languages') {
    audio = `Audio: ${config.audioLanguages || 'choose languages'}`
    if (config.keepNative !== 'false') audio += ' + native'
    if (config.keepCommentary !== 'false') audio += ' + commentary'
    if (config.keepUnknownAudio !== 'false') audio += ' + unknown'
  }
  return config.stereoMix === 'true' ? `${audio} + stereo (${config.mixCodec === 'libopus' ? 'Opus' : 'AAC'})` : audio
}

export function subtitleSummary(config: Step['config']) {
  if (config.subtitleMode === 'none') return 'No subtitles'
  if (config.subtitleMode !== 'languages') return 'All subtitles'
  let subtitles = `Subtitles: ${config.subtitleLanguages || 'choose languages'}`
  if (config.keepUnknownSubtitles !== 'false') subtitles += ' + unknown'
  if (config.keepForced === 'true') subtitles += ' + forced'
  return subtitles
}

export function renderSummary(config: Step['config']) {
  return [config.container === 'mp4' ? 'MP4' : 'MKV', videoSummary(readProfiles(config.videoProfiles)),
    audioSummary(config), subtitleSummary(config)].join(' · ')
}
