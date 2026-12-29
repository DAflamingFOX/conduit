import { isProcessor } from './format'
import { audioSummary, readProfiles, subtitleSummary, videoSummary } from './render'
import type { Condition, Processor, Step } from './types'

export const maxNodes = 96
export const maxDepth = 8
export const fileProcessors: Processor[] = ['file.copy', 'file.gzip', 'media.transcode', 'media.thumbnail', 'media.render']
const mediaKeys = {
  'media.video': ['videoProfiles'],
  'media.guard': ['skipCodecs', 'hdr', 'dolbyVision', 'unsafeVideo', 'protectLossless'],
  'media.size': ['smaller'],
  'media.quality': ['meanSSIM', 'worstSSIM', 'p01SSIM', 'sceneSSIM'],
  'media.adaptive': ['adaptive', 'crfStep', 'crfMax', 'crfRetries'],
  'media.fallback': ['fallback'],
  'media.audio': ['audioMode', 'audioLanguages', 'keepNative', 'nativeLanguages', 'keepCommentary', 'keepUnknownAudio'],
  'media.stereo': ['stereoMix', 'mixCodec', 'mixBitrate'],
  'media.subtitles': ['subtitleMode', 'subtitleLanguages', 'keepUnknownSubtitles', 'keepForced'],
  'media.sample': ['sampleStart', 'sampleDuration'],
}
export const settings = Object.keys(mediaKeys) as (keyof typeof mediaKeys)[]
export const mediaChain: Processor[] = [...settings, 'media.render']
export const isSetting = (name: string) => Object.hasOwn(mediaKeys, name)
export const isFile = (name: string) => name !== 'flow.branch' && !isSetting(name)

// Keys are local to this draft. References survive ID changes and reordering.
export interface Node extends Omit<Step, 'input' | 'then' | 'else'> {
  key: number
  input: number
  then: Node[]
  else: Node[]
  opened?: boolean
  drafts?: Partial<Record<Processor, Step['config']>>
}

export interface Slot {
  lane: Node[]
  index: number
  depth: number
}

export interface Position extends Slot {
  node: Node
  parent?: Position
}

export function positions(steps: Node[]) {
  const result: Position[] = []
  function visit(lane: Node[], depth: number, parent?: Position) {
    lane.forEach((node, index) => {
      const pos = { node, lane, index, depth, parent }
      result.push(pos)
      if (node.processor === 'flow.branch') {
        visit(node.then, depth + 1, pos)
        visit(node.else, depth + 1, pos)
      }
    })
  }
  visit(steps, 0)
  return result
}

export function inputs(pos: Position): Node[] {
  const result = pos.parent ? inputs(pos.parent) : []
  for (let i = 0; i < pos.index; ++i) {
    const node = pos.lane[i]
    if (isFile(node.processor)) result.push(node)
  }
  return result
}

export function moveNode(steps: Node[], from: Position, to: Slot): string {
  const { node, lane, index } = from
  if (node.processor === 'flow.branch') {
    for (const part of positions([node])) {
      if (part.node.processor !== 'flow.branch') continue
      if (part.node.then === to.lane || part.node.else === to.lane) return 'A branch cannot move inside itself.'
      if (part.depth + to.depth >= maxDepth) return `Branches can nest only ${maxDepth} levels deep.`
    }
  }
  const at = to.index - Number(lane === to.lane && index < to.index)
  lane.splice(index, 1)
  to.lane.splice(at, 0, node)
  // Check the whole subtree and downstream consumers before committing the move.
  const broken = positions(steps).find(p => p.node.input && !inputs(p).some(n => n.key === p.node.input))
  if (!broken) return ''
  to.lane.splice(at, 1)
  lane.splice(index, 0, node)
  return `This move would disconnect “${broken.node.id}”. Choose an earlier input on its route first.`
}

function defaults(processor: Processor): Step['config'] {
  if (processor === 'media.guard') return { protectLossless: 'true' }
  if (processor === 'media.subtitles') return { keepForced: 'true' }
  return processor === 'media.transcode' ? { codec: 'libx264', crf: '23', preset: 'medium', container: 'mp4' } : {}
}

export function changeFileProcessor(node: Node, processor: string) {
  if (!isProcessor(processor) || !isFile(processor)) return
  if (isProcessor(node.processor)) {
    node.drafts ??= {}
    node.drafts[node.processor] = node.config
  }
  node.processor = processor
  if (processor === 'media.render') node.input = 0
  node.config = node.drafts?.[processor] ?? defaults(processor)
}

export class Draft {
  private nextKey = 1
  expanded = false

  create(processor: Processor, ids: Set<string>): Node {
    const base = processor === 'media.render' ? 'mux' : processor.split('.')[1]
    let id = base
    for (let n = 2; ids.has(id); n++) id = base + n
    ids.add(id)
    return {
      key: this.nextKey++, id, processor, input: 0, publish: isFile(processor), config: defaults(processor),
      when: processor === 'flow.branch' ? [{ field: 'file.ext', op: 'eq', value: '' }] : [], then: [], else: [],
    }
  }

  open(original: Step[]): Node[] {
    const ids = new Set<string>()
    const keys = new Map<string, number>([['source', 0]])
    function reserve(steps: Step[]) {
      for (const step of steps) {
        ids.add(step.id)
        if (step.then) reserve(step.then)
        if (step.else) reserve(step.else)
      }
    }
    reserve(original)
    for (const id of ids) keys.set(id, this.nextKey++)
    const read = (step: Step): Node => {
      const config = { ...step.config }
      const mux = step.processor === 'media.render'
      if (mux && config.container === 'mp4' && config.attachments === 'true') config.attachments = 'false'
      return {
        key: keys.get(step.id)!, id: step.id, processor: step.processor,
        input: !mux && step.input ? keys.get(step.input) ?? -1 : 0, publish: step.publish,
        config, when: structuredClone(step.when ?? []),
        then: step.then?.map(read) ?? [], else: step.else?.map(read) ?? [],
      }
    }
    const nodes = original.map(read)
    const renders = nodes.filter(n => n.processor === 'media.render')
    if (!nodes.every(n => isFile(n.processor)) || !renders.some(n => legacyRender(n.config))) return nodes

    // A legacy mux had independent defaults. Reset every previously configured
    // group even when the next render omitted it or the previous mux was skipped.
    this.expanded = true
    const full = nodes.length + renders.length * settings.length <= maxNodes
    const active = new Set<string>()
    const result: Node[] = []
    for (const node of nodes) {
      if (node.processor === 'media.render') {
        for (const processor of settings) {
          const keys = mediaKeys[processor]
          const present = keys.some(k => k in node.config)
          if (!full && !present && !active.has(processor)) continue
          const group = this.create(processor, ids)
          group.config = {} // Preserve omitted settings in legacy workflows.
          for (const key of keys) {
            if (!(key in node.config)) continue
            group.config[key] = node.config[key]
            delete node.config[key]
          }
          if (present) active.add(processor)
          else active.delete(processor)
          result.push(group)
        }
      }
      result.push(node)
    }
    return result
  }
}

export function legacyRender(config: Step['config']) {
  return settings.some(p => mediaKeys[p].some(k => k in config))
}

export function conditions(items: Condition[]) {
  return items.map(({ field, op, value }) => ({ field, op, value: op === 'exists' ? '' : value }))
}

export function serialize(steps: Node[], rows: Position[]): Step[] {
  const ids = new Map(rows.map(({ node }) => [node.key, node.id]))
  const write = ({ id, processor, input, config, when, publish, then, else: otherwise }: Node): Step => ({
    id, processor, config, publish, when: conditions(when),
    input: !isFile(processor) ? '' : input ? ids.get(input)! : 'source',
    ...(processor === 'flow.branch' && { then: then.map(write), else: otherwise.map(write) }),
  })
  return steps.map(write)
}

const comparisons = { eq: '=', ne: '≠', gt: '>', lt: '<', gte: '≥', lte: '≤', exists: 'exists', contains: 'contains' }
export function summary({ processor, config: c, when }: Pick<Step, 'processor' | 'config' | 'when'>) {
  switch (processor) {
    case 'flow.branch': {
      if (!when?.length) return 'Add a condition'
      const { field, op, value } = when[0]
      return `${field} ${comparisons[op]} ${op === 'exists' ? '' : value}${when.length > 1 ? ` +${when.length - 1}` : ''}`
    }
    case 'media.video': return videoSummary(readProfiles(c.videoProfiles))
    case 'media.guard': return `HDR: ${c.hdr ?? 'copy'} · DV: ${c.dolbyVision ?? 'copy'}${c.protectLossless === 'true' ? ' · Protect lossless' : ''}`
    case 'media.size': return c.smaller === 'true' ? 'Require smaller video' : 'Any size'
    case 'media.quality': return `Mean ${c.meanSSIM ?? 0} · Worst ${c.worstSSIM ?? 0} · P01 ${c.p01SSIM ?? 0} · Scene ${c.sceneSSIM ?? 0}`
    case 'media.adaptive': return c.adaptive === 'true' ? `CRF +${c.crfStep ?? 2} · Up to ${c.crfMax ?? 36}` : 'Off'
    case 'media.fallback': return c.fallback === 'fail' ? 'Fail the job' : 'Copy original video'
    case 'media.audio': return audioSummary(c)
    case 'media.stereo': return c.stereoMix === 'true' ? `${c.mixCodec === 'libopus' ? 'Opus' : 'AAC'} · ${c.mixBitrate ?? 160} kb/s` : 'Off'
    case 'media.subtitles': return subtitleSummary(c)
    case 'media.sample': return Number(c.sampleDuration) > 0 ? `${c.sampleDuration}s from ${c.sampleStart ?? 0}s` : 'Full file'
    case 'media.render': return c.container === 'mp4' ? 'MP4' : 'MKV'
    case 'media.transcode': return `${c.codec} · ${c.container?.toUpperCase()}`
    default: return ''
  }
}
