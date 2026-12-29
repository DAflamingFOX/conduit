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

export interface Capacity {
  available: number
  total: number
  healthy: boolean
  reason: string
  pool: string
}

export interface SafetySettings {
  freePercent: number
  cacheFloorGB: number
  failureLimit: number
  rejectionPercent: number
  failedRetentionDays: number
  dailyReplacements: number
  backupDays: number
  autoPurgeBackups: boolean
}

export interface SafetyStatus extends SafetySettings {
  holds: SafetyEvent[]
  media: Capacity
  stage: Capacity
  markers: boolean
}

export interface SafetyEvent {
  id: number
  created: number
  cleared: number
  scope: string
  subject: string
  kind: string
  reason: string
}

export interface Worker {
  credential: 'active' | 'revoked' | 'unassigned'
  registered: boolean
  id: string
  name: string
  capabilities: string[]
  hardware: string
  lastSeen: number
  online: boolean
  paused: boolean
  measured: number
  blocked: string
  admission: { cache: Capacity; incoming: Capacity; stage: Capacity; mediaHealthy: boolean }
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

export type ChangeAction = 'install' | 'restore' | 'purge' | 'retire'

export interface ChangeItem {
  id: number
  batchId: number
  artifactId: number
  fileId: number
  workflowId: number
  version: number
  analysisId: number
  path: string
  action: ChangeAction
  phase: string
  oldHash: string
  newHash: string
  relativeBackup: string
  beforeBytes: number
  afterBytes: number
  reservedBytes: number
  created: number
  finished: number
  backupExpires: number
  backupState: string
  error: string
  warnings: string[] | null
  removed: number[] | null
  blocked: string
}

export interface Review {
  reviewId: string
  expires: number
  items: ChangeItem[]
}

export interface ChangeBatch {
  id: number
  action: ChangeAction
  actor: string
  state: string
  items: ChangeItem[]
}

interface Lifecycle {
  replaced: boolean
  retired: boolean
  backupState: '' | 'installed' | 'restored' | 'purged' | 'legacy'
  backupExpires: number
}

export interface Artifact extends Lifecycle {
  id: number
  step: string
  path: string
  size: number
  replaceable: boolean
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

export interface Replacement {
  artifactId: number
  jobId: number
  path: string
  workflow: string
  version: number
  beforeBytes: number
  afterBytes: number
  finished: number
  blocked: string
}

export interface Frame {
  ordinal: number
  time: number
  score: number
}

export interface Comparison {
  path: string
  handle: string
  expires: number
  blocked: string
  findings: Finding[]
  quality: { copied: boolean; mean: number; worst: Frame; count: number }
  sourceOffset: number
  resultOffset: number
}

export interface StreamLabel {
  index: number
  codec: string
  language?: string
  title?: string
  channels?: number
  layout?: string
  flags?: string[]
  width?: number
  height?: number
  pixelFormat?: string
  hdr?: string
}

export interface Finding {
  step: string
  kind: 'plan' | 'trial' | 'streams' | 'picture' | 'timing' | 'decode' | 'quality' | 'size' | 'hdr' | 'fallback' | 'integrity'
  status: 'pass' | 'fail' | 'warning' | 'skipped' | 'notRun'
  reason: string
  data?: {
    copied?: boolean
    mean?: number
    worst?: Frame
    count?: number
    beforeChapters?: number
    afterChapters?: number
    beforeBytes?: number
    afterBytes?: number
    tracks?: {
      index: number
      outputIndex?: number
      before?: StreamLabel
      after?: StreamLabel
      kind: string
      action: 'copy' | 'encode' | 'drop' | 'mix' | 'convert'
      beforeBytes?: number
      afterBytes?: number
      reason: string
    }[]
    scenes?: { start: number; end: number; frames: number; meanSSIM: number }[]
    trial?: number
    maxTrials?: number
    [field: string]: unknown
  }
}

export interface JobReport {
  jobId: number
  fileId: number
  workflowId: number
  version: number
  inputBytes?: number
  status: Status
  attempts: (Omit<Attempt, 'error'> & {
    failureKind: string
    available: boolean
    peakMemoryBytes?: number
    worker: Finding[]
    server: Finding[]
    rejectionState: string
  })[]
  artifacts: (Lifecycle & {
    id: number
    step: string
    size: number
    decision: 'verified' | 'review' | 'ineligible' | 'unavailable'
    sourceSHA256: string
    outputSHA256: string
    report: Finding[]
  })[]
}

export interface Settings {
  scanInterval: number
  maxAttempts: number
  replacementEnabled: boolean
}

export interface Snapshot {
  pendingReplacements: number
  changeRevision: number
  attentionCount: number
  holds: SafetyEvent[]
  safetyRevision: number
  safety: SafetySettings
  analysisRevision: number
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

export interface AnalysisSummary {
  id: number
  libraryId: number
  generation: number
  workflowId: number
  version: number
  status: 'running' | 'completed' | 'cancelled' | 'failed' | 'interrupted'
  created: number
  finished: number
  error: string
  total: number
  processed: number
  totals: Record<string, number>
  bytes: number
  estimate: { covered: number; elapsedMs?: number; savingsBytes?: number }
  current: boolean
}

interface StreamDecision {
  index: number
  kind: string
  codec: string
  language: string
  tag: string
  label: string
  layout: string
  channels: number
  default: boolean
  forced: boolean
  original: boolean
  dub: boolean
  commentary: boolean
  action: 'copy' | 'mix' | 'convert' | 'drop'
  evidence: string
  reason: string
  outputCodec: string
  outputLabel: string
  outputDefault: boolean
  uncertain: boolean
}

interface RenderPreview {
  videoAction: string
  profile: string
  container: string
  chapters: string
  streams: StreamDecision[]
}

export interface AnalysisItem {
  analysisId: number
  fileId: number
  revision: string
  path: string
  category: string
  size: number
  excluded: boolean
  reviewed: boolean
  jobId: number
  overrides: { keepIndices: number[]; nativeLanguages: string }
  details: {
    protected: boolean
    cacheBudgetBytes?: number
    stageBudgetBytes?: number
    needsReview: boolean
    provisional: boolean
    duplicate: boolean
    correctable: boolean
    reasons: string[]
    required: string[]
    workers: string[]
    operations: {
      id: string
      kind: string
      config: Record<string, string>
      outputs: string[]
      preview?: { category: string; reasons: string[]; details?: RenderPreview }
    }[]
  }
}
