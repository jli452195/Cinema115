import type { P115Account, P115RecycleCleanSettings, P115RecycleCleanView } from '../types/p115Accounts'

// 统一处理鉴权和非 JSON 错误，避免代理异常时出现 JSON 解析乱码提示。
export async function p115Request<T>(token: string, path: string, init: RequestInit = {}): Promise<T> {
  const response = await fetch(`/api/admin/p115/${path}`, {
    ...init,
    cache: 'no-store',
    headers: { Authorization: `Bearer ${token}`, ...(init.body instanceof FormData ? {} : { 'Content-Type': 'application/json' }) },
  })
  if (response.status === 204) return undefined as T
  const data = await response.json().catch(() => null)
  if (!response.ok) {
    // 保留状态和结构化回执，云下载可区分明确失败与网关中断后结果未知。
    const message = response.status === 401 ? '管理员登录已过期，请返回首页重新登录' : data?.error ?? `请求失败（HTTP ${response.status}）`
    throw Object.assign(new Error(message), { status: response.status, responseData: data })
  }
  if (!data) throw Object.assign(new Error('接口未返回有效数据，请检查后端服务'), { status: response.status })
  return data as T
}

export function saveRecycleClean(token: string, id: string, settings: P115RecycleCleanSettings, signal: AbortSignal) {
  return p115Request<{ recycleClean: P115RecycleCleanView; accounts: P115Account[] }>(
    token, `accounts/${encodeURIComponent(id)}/recycle-clean`,
    { method: 'PUT', body: JSON.stringify(settings), signal },
  )
}

export function runRecycleClean(token: string, id: string, revision: number, signal: AbortSignal) {
  return p115Request<{ recycleClean: P115RecycleCleanView }>(
    token, `accounts/${encodeURIComponent(id)}/recycle-clean/run`,
    { method: 'POST', body: JSON.stringify({ revision }), signal },
  )
}
