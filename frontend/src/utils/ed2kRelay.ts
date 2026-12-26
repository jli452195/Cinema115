import type { ED2KRelayBlocker, ED2KRelayJob, RelayFilter } from '../types/ed2kRelay'

const relaySources = [
  { value: 'cloud_download', label: '云下载' },
  { value: 'ed2k_share', label: 'ED2K 分享' },
  { value: 'ed2k_strm', label: 'ED2K STRM' },
] as const

export const relayFilters = [
  { value: '', label: '全部' },
  { value: 'attention', label: '需处理' },
  ...relaySources,
] as const satisfies readonly { value: RelayFilter; label: string }[]

export function relaySourceLabel(source: string) {
  return relaySources.find(option => option.value === source)?.label ?? '未知来源'
}

export function canDismissBlocker(blocker: ED2KRelayBlocker | undefined, currentJobId?: string): blocker is ED2KRelayBlocker {
  return !!blocker?.canDismiss && !!blocker.jobId && blocker.jobId !== currentJobId
}

// 确认期间轮询可能改变阻塞关系，只允许操作确认时展示的外部任务。
export function matchesDismissibleBlocker(
  confirmed: ED2KRelayBlocker,
  latest: ED2KRelayBlocker | undefined,
  currentJobId?: string,
) {
  return confirmed.canDismiss && canDismissBlocker(latest, currentJobId)
    && latest.jobId === confirmed.jobId && latest.sourceModule === confirmed.sourceModule
}

export function canRetryRelay(job: ED2KRelayJob) {
  if (job.canRetryCleanup || job.status === 'failed') return false
  return job.status === 'attention' || job.cleanupState === 'attention'
}

export function canDeleteRelay(job: ED2KRelayJob) {
  if (typeof job.canDelete === 'boolean') return job.canDelete
  return !job.canRetryCleanup && ['completed', 'failed', 'cancelled'].includes(job.status)
    && (job.cleanupState === 'none' || job.cleanupState === 'done')
}
