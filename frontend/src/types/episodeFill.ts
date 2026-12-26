/**
 * 剧集一键补缺集（分享 STRM）的前端类型定义。
 * 与后端 /api/admin/library/tv/:id/episode-fill/* 及 /api/admin/episode-fill/jobs/:id 契约对齐。
 */

export type EpisodeFillSource = 'ed2k' | 'share115'

export type EpisodeFillShareMode = 'direct' | 'reshare'

export type EpisodeFillShareOwnership = 'own' | 'external'

export type EpisodeFillDelivery = 'share_strm' | 'ed2k_strm' | 'cloud_download' | 'share_transfer'

export type EpisodeFillStrategy = 'season_consistency' | 'quality_first'

export interface EpisodeFillCloudTarget {
  profileId: string
  accountId: string
  targetCID: string
}

export type EpisodeFillShareTransferTarget = EpisodeFillCloudTarget

export interface EpisodeCoordinate {
  season: number
  episode: number
}

export interface EpisodeFillScope {
  seasons?: number[]
  episodes?: EpisodeCoordinate[]
}

export interface EpisodeFillCandidateInput {
  id: string
  url: string
  name?: string
  version?: string
  versionKey?: string
  season?: number
  episode?: number
  ambiguousEpisode?: boolean
}

export interface EpisodeFillShareCandidateInput {
  id: string
  shareUrl: string
  title: string
  episode?: string
  specs?: string[]
  size?: string
  postedAt?: string
  channelTitle?: string
  versions?: string[]
}

export interface EpisodeFillPlanRequest {
  source: EpisodeFillSource
  strategy: EpisodeFillStrategy
  scope?: EpisodeFillScope
  searchIncomplete: boolean
  autoProbe?: boolean
  candidates?: EpisodeFillCandidateInput[]
  shareCandidates?: EpisodeFillShareCandidateInput[]
}

export interface EpisodeFillProbeRequest extends EpisodeFillPlanRequest {
  probeIds?: string[]
  maxLinks?: number
  maxRequests?: number
}

export interface EpisodeFillReadinessIssue {
  code: string
  field: string
  message: string
  settingsRoute: string
}

export interface EpisodeFillReadiness {
  ready: boolean
  setupMessage: string
  outputDir: string
  stagingPath: string
  issues: EpisodeFillReadinessIssue[]
}

export interface EpisodeFillPlanSummary {
  missingTotal: number
  selectedCount: number
  skippedCount: number
  uncoveredCount: number
  inFlightCount: number
  batchCount: number
  ignoredCandidateCount?: number
  probePendingCount?: number
  probeRequestsUsed?: number
  sourceShareCount?: number
}

export type EpisodeFillEvidence = 'snapshot' | 'declared'

export interface EpisodeFillPlannedEpisode {
  season: number
  episode: number
  candidateId: string
  url?: string
  shareUrl?: string
  evidence?: EpisodeFillEvidence
  ownership?: EpisodeFillShareOwnership
  transferSupported?: boolean
  fileName: string
  size: number
  version: string
  qualityLabel: string
  score: number
  reason: string
  batchIndex: number
}

export interface EpisodeFillProbeCandidate {
  id: string
  shareUrl: string
  title: string
  specs: string[]
  size: string
  postedAt: string
  reason: string
}

export type EpisodeFillSkipCode =
  | 'duplicate_filename'
  | 'ambiguous_episode'
  | 'in_flight'
  | 'unsupported_numbering'
  | 'invalid_video'
  | 'size_conflict'
  | 'invalid_link'
  | string

export interface EpisodeFillSkippedItem {
  season: number
  episode: number
  candidateId: string
  fileName: string
  code: EpisodeFillSkipCode
  reason: string
}

export interface EpisodeFillPlannedBatch {
  index: number
  seasons: number[]
  count: number
  outputDir: string
}

export interface EpisodeFillPlan {
  planId: string
  expiresAt: string
  tmdbId: number
  source: EpisodeFillSource
  shareMode?: EpisodeFillShareMode
  strategy: EpisodeFillStrategy
  numberingRevision: number
  searchIncomplete: boolean
  readiness: EpisodeFillReadiness
  summary: EpisodeFillPlanSummary
  episodes: EpisodeFillPlannedEpisode[]
  skipped: EpisodeFillSkippedItem[]
  uncovered: EpisodeCoordinate[]
  batches: EpisodeFillPlannedBatch[]
  probeCandidates?: EpisodeFillProbeCandidate[]
  probeNotice?: string
  probeRecommendation?: string
}

export interface EpisodeFillPlanResponse {
  plan: EpisodeFillPlan
}

export interface EpisodeFillApplyRequest {
  planId: string
  requestId: string
  delivery?: EpisodeFillDelivery
  selectedEpisodes?: EpisodeCoordinate[]
  ed2kStrmTargetId?: string
  cloudDownloadTarget?: EpisodeFillCloudTarget
  shareTransferTarget?: EpisodeFillShareTransferTarget
}

export type EpisodeFillJobStatus =
  | 'queued'
  | 'running'
  | 'written'
  | 'in_library'
  | 'partial'
  | 'attention'
  | 'failed'

export type EpisodeFillJobStage =
  | 'completed'
  | 'queued'
  | 'preparing'
  | 'publishing'
  | 'written'
  | 'refreshing_emby'
  | 'in_library'
  | 'attention'
  | 'failed'

export type EpisodeFillJobBatchStatus =
  | 'queued'
  | 'preparing'
  | 'publishing'
  | 'attention'
  | 'completed'
  | 'failed'

export type EpisodeFillJobItemStatus =
  | 'queued'
  | 'preparing'
  | 'written'
  | 'in_library'
  | 'failed'
  | 'excluded'
  | 'attention'

export interface EpisodeFillJobBatch {
  index: number
  ed2kShareTaskId: string
  status: EpisodeFillJobBatchStatus
  message: string
  shareUrl: string
  written: number
  total: number
}

export interface EpisodeFillJobItem {
  season: number
  episode: number
  candidateId: string
  fileName: string
  batchIndex: number
  ed2kShareTaskId: string
  status: EpisodeFillJobItemStatus
  writtenPath: string
  message: string
}

export interface EpisodeFillJob {
  id: string
  tmdbId: number
  source: EpisodeFillSource
  delivery?: EpisodeFillDelivery
  strategy: EpisodeFillStrategy
  status: EpisodeFillJobStatus
  stage: EpisodeFillJobStage
  message: string
  outputDir: string
  createdAt: string
  updatedAt: string
  total: number
  writtenCount: number
  inLibraryCount: number
  failedCount: number
  excludedCount?: number
  dismissed?: boolean
  cleanupWarning: string
  batches: EpisodeFillJobBatch[]
  items: EpisodeFillJobItem[]
}

export interface EpisodeFillJobResponse {
  job: EpisodeFillJob
}

export interface EpisodeFillJobsResponse {
  jobs: EpisodeFillJob[]
}

export interface EpisodeFillErrorBody {
  error: string
  code?: string
}
