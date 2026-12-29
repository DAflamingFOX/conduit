export interface Library {
  id: number
  name: string
  path: string
  fileCount: number
  lastScan: number
  scanning: boolean
  error: string
}

export interface IndexedFile {
  id: number
  libraryId: number
  path: string
  size: number
  modified: number
  metadata: Record<string, string>
}

export interface Condition {
  field: string
  op: 'eq' | 'ne' | 'contains' | 'exists' | 'gt' | 'lt' | 'gte' | 'lte'
  value: string
}

export type Processor =
  | 'file.copy' | 'file.gzip' | 'media.transcode' | 'media.thumbnail' | 'flow.branch'
  | 'media.video' | 'media.guard' | 'media.size' | 'media.quality' | 'media.adaptive'
  | 'media.audio' | 'media.stereo' | 'media.subtitles' | 'media.sample' | 'media.fallback' | 'media.render'

export interface Step {
  id: string
  processor: string // A saved version may reference a processor no longer available.
  input: string
  config: Record<string, string>
  when: Condition[]
  publish: boolean
  then?: Step[]
  else?: Step[]
}

export interface Workflow {
  id: number
  version: number
  name: string
  libraryId: number
  automatic: boolean
  rules: Condition[]
  steps: Step[]
}

export interface Worker {
  id: string
  name: string
  capabilities: string[]
  hardware: string
  lastSeen: number
  online: boolean
  paused: boolean
}

export type Status = 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled'

interface Attempt {
  id: number
  workerId: string
  status: Status | 'expired'
  started: number
  finished: number
  error: string
}

export interface Artifact {
  id: number
  step: string
  path: string
  size: number
  replaceable: boolean
  replaced: boolean
}

export interface Job {
  id: number
  fileId: number
  path: string
  workflowId: number
  workflowName: string
  version: number
  status: Status
  progress: number
  step: string
  workerId: string
  error: string
  created: number
  finished: number
  attempts: Attempt[]
  artifacts: Artifact[]
}

export interface Settings {
  scanInterval: number
  maxAttempts: number
  replacementEnabled: boolean
}

export interface Snapshot {
  libraries: Library[]
  workflows: Workflow[]
  workers: Worker[]
  jobs: Job[]
  recent: Job[]
  settings: Settings
  stats: {
    files: number
    bytes: number
    queued: number
    running: number
    succeeded: number
    failed: number
    cancelled: number
    online: number
    outputBytes: number
  }
}
