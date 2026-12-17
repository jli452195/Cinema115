import { ed2kDate, ed2kLinks, ed2kRequestID, ed2kSize } from './ed2kSTRM'
import { STRM_ROOT, strmDirectoryName } from './strmDirectory'
import type {
  ED2KShareBatchStatus,
  ED2KShareBatchSummary,
  ED2KShareItemStatus,
} from '../types/ed2kShare'

export { ed2kDate, ed2kLinks, ed2kRequestID, ed2kSize }

export function ed2kShareOutputDirectoryLabel(path: string): string {
  return path === STRM_ROOT ? strmDirectoryName(path) : path || '默认目录'
}

export const ED2K_SHARE_PAGE_SIZE = 20
export const ED2K_SHARE_POLL_INTERVAL_MS = 5000

const ACTIVE_BATCH_STATUSES: ReadonlySet<ED2KShareBatchStatus> = new Set([
  'queued',
  'preparing',
  'publishing',
])

export function isED2KShareBatchActive(status: ED2KShareBatchStatus): boolean {
  return ACTIVE_BATCH_STATUSES.has(status)
}

export function hasActiveED2KShareBatches(tasks: readonly ED2KShareBatchSummary[]): boolean {
  return tasks.some(task => isED2KShareBatchActive(task.status))
}

export function ed2kShareBatchStatusLabel(status: ED2KShareBatchStatus): string {
  const labels: Record<ED2KShareBatchStatus, string> = {
    queued: '排队中',
    preparing: '准备中',
    publishing: '发布中',
    attention: '待处理',
    completed: '已完成',
  }
  return labels[status] ?? status
}

export function ed2kShareBatchStatusTone(
  status: ED2KShareBatchStatus,
): 'info' | 'warning' | 'success' {
  if (status === 'completed') return 'success'
  if (status === 'attention') return 'warning'
  return 'info'
}

export function ed2kShareItemStatusLabel(status: ED2KShareItemStatus): string {
  const labels: Record<ED2KShareItemStatus, string> = {
    queued: '排队中',
    waiting: '等待中',
    downloading: '处理中',
    attention: '待核对',
    ready: '已就绪',
    failed: '失败',
    excluded: '已排除',
  }
  return labels[status] ?? status
}

export function ed2kShareItemStatusTone(
  status: ED2KShareItemStatus,
): 'neutral' | 'info' | 'success' | 'danger' | 'muted' | 'warning' {
  switch (status) {
    case 'ready':
      return 'success'
    case 'failed':
      return 'danger'
    case 'excluded':
      return 'muted'
    case 'waiting':
      return 'info'
    case 'downloading':
      return 'info'
    case 'attention':
      return 'warning'
    default:
      return 'neutral'
  }
}

/**
 * 规范化本次输出相对目录：仅去除首尾空白，留空返回 undefined 以沿用后端默认目录。
 * 具体相对路径合法性交由后端统一校验。
 */
export function normalizeED2KShareOutputDir(raw: string): string | undefined {
  const trimmed = raw.trim()
  return trimmed ? trimmed : undefined
}

export function sameED2KSharePayload(
  left: { links: readonly string[]; outputDir?: string },
  right: { links: readonly string[]; outputDir?: string },
): boolean {
  if ((left.outputDir ?? '') !== (right.outputDir ?? '')) return false
  if (left.links.length !== right.links.length) return false
  return left.links.every((link, index) => link === right.links[index])
}

/**
 * 计算执行「只分享已就绪 N 条」时将被排除的条目数。
 */
export function ed2kShareExcludedOnPublishReady(
  batch: Pick<ED2KShareBatchSummary, 'total' | 'readyCount'>,
): number {
  return Math.max(0, batch.total - batch.readyCount)
}
