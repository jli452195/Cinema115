import { p115Request } from './p115-api'
import { ed2kRequestID } from '../utils/ed2kSTRM'
import type { CloudDownloadReceipt } from '../types/ed2kRelay'

export interface CloudDownloadTarget {
  id: string
  name: string
  accountId: string
  targetCID: string
  targetPath: string
  ready: boolean
}

export interface CloudDownloadProfilesResponse {
  accountId: string
  profiles: CloudDownloadTarget[]
}

export interface CloudDownloadTargetSnapshot {
  profileId: string
  accountId: string
  targetCID: string
  targetPath: string
}

// 仅用于整理下载暂存目录编辑与旧配置显式导入。
export function loadCloudDownloadConfig(token: string, signal: AbortSignal) {
  return p115Request<{ accountId: string; targetCID: string; targetPath: string }>(token, 'cloud-download/config', {
    signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
  })
}

export function loadCloudDownloadProfiles(token: string, signal: AbortSignal) {
  return p115Request<CloudDownloadProfilesResponse>(token, 'cloud-download/profiles', {
    signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
  })
}

export function isCloudTargetChangedError(reason: unknown): boolean {
  const error = reason as { status?: number; code?: string; responseData?: { code?: string } } | null
  if (!error || isCloudDownloadUncertain(reason)) return false
  return error.code === 'cloud_target_changed' || (error.status === 409 && error.responseData?.code === 'cloud_target_changed')
}

export function isCloudDownloadUncertain(reason: unknown): boolean {
  const error = reason as { status?: number; outcomeUncertain?: boolean; responseData?: { outcomeUncertain?: boolean } } | null
  return !!(error?.outcomeUncertain || error?.responseData?.outcomeUncertain || (error?.status ?? 0) >= 500)
}

// 网页、观影、蜜柑与 TG 共用提交预算、目标快照校验及回执处理。
export async function submitCloudDownload(token: string, target: CloudDownloadTargetSnapshot, url: string, signal: AbortSignal, requestId = ed2kRequestID()): Promise<CloudDownloadReceipt> {
  if (!target.profileId || !target.accountId || !target.targetCID) throw new Error('请先选择有效的云下载目录')
  try {
    const receipt = await p115Request<CloudDownloadReceipt>(token, 'cloud-download/tasks', {
      method: 'POST',
      body: JSON.stringify({ profileId: target.profileId, accountId: target.accountId, targetCID: target.targetCID, url, requestId }),
      signal: AbortSignal.any([signal, AbortSignal.timeout(95000)]),
    })
    if (receipt?.accepted === true && !isCloudDownloadUncertain(receipt)) return receipt
  } catch (reason) {
    // 代理也可能返回带 error 的 JSON，只有明确拒绝的客户端错误才能安全释放请求编号。
    if (isCloudTargetChangedError(reason)) throw reason
    const httpError = reason as { status?: number; responseData?: { error?: string; accepted?: boolean } } | null
    const data = httpError?.responseData
    if ([400, 401, 403, 404, 409, 413, 422].includes(httpError?.status ?? 0) && !isCloudDownloadUncertain(reason)
      && data?.accepted !== true && typeof data?.error === 'string' && data.error.trim()) throw reason
  }
  throw Object.assign(new Error('处理结果尚未确认，请核对近期转存记录与 115 云下载'), { outcomeUncertain: true })
}

export function cloudDownloadFeedback(targetPath: string, receipt: CloudDownloadReceipt) {
  const { job } = receipt
  if (!receipt.relayed && !job && !receipt.relayJobId) return { kind: 'success', message: cloudDownloadNotice(targetPath) }
  const path = job?.primaryTargetPath || targetPath
  const directory = !path || path === '/' ? '115 根目录' : path
  switch (job?.status) {
    case 'completed': return { kind: 'success', message: `已转存至「${directory}」。` }
    case 'failed': return { kind: 'error', message: '转存失败，请在近期转存记录查看原因。' }
    case 'attention': return { kind: 'warning', message: '转存需处理，请在近期转存记录核对。' }
    case 'cancelled': return { kind: 'warning', message: '转存已取消。' }
  }
  const status = job?.status === 'running' ? '处理中' : job?.status === 'queued' ? '排队中' : '已受理'
  return { kind: 'success', message: `转存${status}，目标目录「${directory}」。` }
}

export function cloudDownloadNotice(targetPath: string): string {
  return `已提交 1 条（${!targetPath || targetPath === '/' ? '115 根目录' : targetPath}）`
}
