/**
 * 剧集一键补缺集（分享 STRM）的前端类型定义。
 * 与后端 /api/admin/library/tv/:id/episode-fill/* 及 /api/admin/episode-fill/jobs/:id 契约对齐。
 */

export type EpisodeFillSource = 'ed2k'

export type EpisodeFillDelivery = 'share_strm' | 'ed2k_strm' | 'cloud_download'

export type EpisodeFillStrategy = 'season_consistency' | 'quality_first'

export interface EpisodeFillCloudTarget {
  profileId: string
  accountId: string
  targetCID: string
}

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

export interface EpisodeFillPlanRequest {
  source: EpisodeFillSource
  strategy: EpisodeFillStrategy
  scope?: EpisodeFillScope
  searchIncomplete: boolean
  candidates: EpisodeFillCandidateInput[]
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
}

export interface EpisodeFillPlannedEpisode {
  season: number
  episode: number
  candidateId: string
  url?: string
  fileName: string
  size: number
  version: string
  qualityLabel: string
  score: number
  reason: string
  batchIndex: number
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
  strategy: EpisodeFillStrategy
  numberingRevision: number
  searchIncomplete: boolean
  readiness: EpisodeFillReadiness
  summary: EpisodeFillPlanSummary
  episodes: EpisodeFillPlannedEpisode[]
  skipped: EpisodeFillSkippedItem[]
  uncovered: EpisodeCoordinate[]
  batches: EpisodeFillPlannedBatch[]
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
