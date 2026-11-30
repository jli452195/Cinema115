export type MediaQualitySlotId = 'dv' | 'hdr' | 'sdr'

export type MediaQualityDynamicRange = 'dv' | 'hdr' | 'sdr'

export type MediaQualityRetentionMode = 'priority' | 'slots'

export type MediaQualityPreserveTrait = 'mandarin' | 'zh' | 'zh-styled-ass'

export type MediaQualityWorkKind = 'movie' | 'tv'

export type MediaQualityComparisonKind = '' | 'movie' | 'tv'

export type MediaQualityInputSizeSource = 'manual' | 'share115'

export type MediaQualitySlotMetric = 'fileSize' | 'videoBitrate'

export type MediaQualitySlotMetricStatus = 'applied' | 'missing' | 'incomparable' | 'disabled'

export type MediaQualitySlotMetricReason = 'scope' | 'specification'

export type MediaQualitySlotStatus = 'selected' | 'empty' | 'disabled' | 'skipped' | 'unavailable'

export type MediaQualityCandidateRetentionStatus =
  | 'selected'
  | 'not-selected'
  | 'excluded'
  | 'protected'
  | 'pending'
  | 'fallback'

export interface MediaQualityPolicyItem {
  id: string
  points: number
}

export interface MediaQualityPolicyGroup {
  id: string
  weight: number
  items: MediaQualityPolicyItem[]
}

export interface MediaQualitySlotPolicy {
  id: MediaQualitySlotId
  capacity: number
}

export interface MediaQualityRetentionMatch {
  dynamicRanges?: string[]
  resolutions?: string[]
  sources?: string[]
  videoCodecs?: string[]
  audio?: string[]
  subtitles?: string[]
}

export interface MediaQualityRetentionRule {
  id: string
  label: string
  enabled: boolean
  capacity: number
  match: MediaQualityRetentionMatch
}

export interface MediaQualityRetentionPolicy {
  mode: MediaQualityRetentionMode
  priorities: MediaQualityRetentionRule[]
  slots: MediaQualityRetentionRule[]
  fallbackEnabled: boolean
  allowedRanges?: MediaQualityDynamicRange[]
  minResolution?: string
  preserve?: MediaQualityPreserveTrait[]
}

export interface MediaQualityPolicy {
  groups: MediaQualityPolicyGroup[]
  slots: MediaQualitySlotPolicy[]
  retention?: MediaQualityRetentionPolicy
}

export interface MediaQualityCatalogItem {
  id: string
  label: string
}

export interface MediaQualityGroupDefinition {
  id: string
  label: string
  items: MediaQualityCatalogItem[]
}

export interface MediaQualitySettingsResponse {
  revision: number
  policy: MediaQualityPolicy
  defaults: MediaQualityPolicy
  catalog: MediaQualityGroupDefinition[]
}

export interface MediaQualitySaveRequest {
  expectedRevision: number
  policy: MediaQualityPolicy
}

export interface MediaQualityPreviewCandidateInput {
  id: string
  name: string
  sizeBytes?: string
  sizeSource?: MediaQualityInputSizeSource
  durationSeconds?: number
}

export interface MediaQualityShareCandidateDraft {
  key: string
  name: string
  sizeBytes?: string
  sizeSource?: 'share115'
}

export interface MediaQualityPreviewWorkInput {
  kind: MediaQualityWorkKind
  tmdbId: number
  season?: number
  episode?: number
}

export interface MediaQualityPreviewRequest {
  policy?: MediaQualityPolicy
  candidates: MediaQualityPreviewCandidateInput[]
  comparisonKind?: MediaQualityWorkKind
  work?: MediaQualityPreviewWorkInput
}

export interface MediaQualityScoreBreakdown {
  groupId: string
  itemId: string
  points: number
  weight: number
  score: number
  source?: string
}

export interface MediaQualityCandidateResult {
  id: string
  name: string
  current?: boolean
  slotId?: string
  slotHint?: MediaQualitySlotId
  slotState?: string
  slotSource?: string
  dynamicRange?: MediaQualityDynamicRange | string
  retentionStatus?: MediaQualityCandidateRetentionStatus | string
  retentionReason?: string
  status: 'ranked' | 'unclassified'
  score: number
  breakdown: MediaQualityScoreBreakdown[]
  unknown: string[]
  conflicts: string[]
  inferred?: boolean
  inferredFields?: string[]
  sizeBytes?: string
  videoBitrateBps?: string
  durationSeconds?: number
  sizeSource?: string
  videoBitrateSource?: string
}

export interface MediaQualitySlotResult {
  id: string
  label?: string
  capacity?: number
  status?: MediaQualitySlotStatus | string
  fallback?: boolean
  candidateIds: string[]
  rankedCandidateIds: string[]
  metric?: MediaQualitySlotMetric | string
  metricStatus?: MediaQualitySlotMetricStatus | string
  metricReason?: MediaQualitySlotMetricReason | string
  scopeSuggestion?: MediaQualityWorkKind | string
  metricTieBreak?: boolean
}

export type MediaQualityLibraryStatus = 'ready' | 'empty' | 'unavailable' | 'incomplete'

export interface MediaQualityPreviewResponse {
  revision: string
  mode?: MediaQualityRetentionMode | string
  fallbackStatus?: string
  candidates: MediaQualityCandidateResult[]
  slots: MediaQualitySlotResult[]
  libraryStatus?: MediaQualityLibraryStatus
  libraryMessage?: string
}

export interface MediaQualityValidationIssue {
  scope: 'slot' | 'group' | 'item' | 'retention'
  groupId?: string
  itemId?: string
  slotId?: MediaQualitySlotId
  ruleId?: string
  mode?: MediaQualityRetentionMode
  message: string
}

export interface Share115FilesRequest {
  url: string
  password?: string
  cid?: string
  offset?: number
}

export interface Share115FileItem {
  id: string
  name: string
  size: number
  directory: boolean
  sha1?: string
}

export interface Share115FilesResponse {
  files: Share115FileItem[]
  count: number
  offset: number
}
