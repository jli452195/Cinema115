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
  throw Object.assign(new Error('处理结果尚未确认，请先到 115 云下载核对，并查看 ED2K 中转进度'), { outcomeUncertain: true })
}

export const relayExecutorLabels = { pool: '小号中转', instant: '零额度秒传', primary: '主账号直下' }

export function cloudDownloadFeedback(targetPath: string, receipt: CloudDownloadReceipt) {
  const { job } = receipt
  const id = receipt.relayJobId || job?.id
  if (!receipt.relayed && !job && !id) return { kind: 'success', message: cloudDownloadNotice(targetPath) }
  const path = job?.primaryTargetPath || targetPath
  const directory = !path || path === '/' ? '115 根目录' : path
  const executor = job?.executorKind && relayExecutorLabels[job.executorKind]
  const detail = [id && `任务号 ${id}`, executor].filter(Boolean).join('，')
  const suffix = detail ? `${detail}。` : ''
  switch (job?.status) {
    case 'completed': return { kind: 'success', message: `ED2K 中转已交付至「${directory}」。${suffix}` }
    case 'failed': return { kind: 'error', message: `ED2K 中转失败，请在 ED2K 中转进度查看原因。${suffix}` }
    case 'attention': return { kind: 'warning', message: `ED2K 中转需处理，请在 ED2K 中转进度核对原任务。${suffix}` }
    case 'cancelled': return { kind: 'warning', message: `ED2K 中转已取消，请在 ED2K 中转进度核对原任务。${suffix}` }
  }
  const status = job?.status === 'running' ? '处理中' : job?.status === 'queued' ? '排队中' : '已受理'
  return { kind: 'success', message: `ED2K 中转${status}，目标目录「${directory}」。${suffix}` }
}

export function cloudDownloadNotice(targetPath: string): string {
  return `已提交 1 条（${!targetPath || targetPath === '/' ? '115 根目录' : targetPath}）`
}
