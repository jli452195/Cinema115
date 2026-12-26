/**
 * ED2K 转 115 分享功能的前端类型定义。
 * 独立于旧 ED2K STRM 模块，与后端 /api/admin/p115/ed2k-share 接口契约保持一致。
 */

import type { ED2KRelayBlocker } from './ed2kRelay'

export type ED2KShareBatchStatus =
  | 'queued'
  | 'preparing'
  | 'publishing'
  | 'attention'
  | 'completed'

export type ED2KShareItemStatus =
  | 'queued'
  | 'waiting'
  | 'downloading'
  | 'attention'
  | 'ready'
  | 'failed'
  | 'excluded'

export interface ED2KShareBatchSummary {
  id: string
  revision: number
  status: ED2KShareBatchStatus
  message?: string
  shareUrl?: string
  outputDir: string
  createdAt: string
  updatedAt: string
  total: number
  readyCount: number
  failedCount: number
  excludedCount: number
  written: number
  canRetry: boolean
  canDelete: boolean
  canPublishReady: boolean
}

export interface ED2KShareBatchItem {
  id: string
  name: string
  size: number
  status: ED2KShareItemStatus
  relayJobId?: string
  blocker?: ED2KRelayBlocker
  message?: string
}

export interface ED2KShareBatchDetail extends ED2KShareBatchSummary {
  items: ED2KShareBatchItem[]
}

export interface ED2KShareStateResponse {
  ready: boolean
  setupMessage?: string
  defaultOutputDir: string
  maxLinks: number
  tasks: ED2KShareBatchSummary[]
  hasMore: boolean
}

export interface ED2KShareCreateTaskPayload {
  requestId: string
  links: string[]
  outputDir?: string
}

export interface ED2KShareTaskResponse {
  task: ED2KShareBatchDetail
}

export interface ED2KShareRevisionPayload {
  revision: number
}

export interface ED2KShareErrorBody {
  error: string
  code?: string
}

/**
 * 提交结果未知时保留的幂等快照：
 * 再次确认时原样重放 requestId 与 payload，避免后端已受理时重复建批。
 */
export interface ED2KSharePendingSubmission {
  requestId: string
  links: string[]
  outputDir?: string
  errorMessage: string
}

export type ED2KShareTaskBusyAction = 'retry' | 'publish-ready' | 'delete' | 'unlock'

export interface ED2KShareCleanup {
  task: ED2KShareBatchSummary
  blocker?: ED2KRelayBlocker
}
