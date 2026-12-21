import { nanShareRequest, type NanShareConfigView } from '../types/nanshare'
import type { RE0Provider, TgtoDriveConfigView } from '../types/tgtoDrive'

export async function tgtoDriveRequest<T>(token: string, signal: AbortSignal, path: 'config' | 'verify' | 'search-test' | 'search' | 'unlock', method = 'GET', body?: object): Promise<T> {
  const response = await fetch('/api/admin/tgtodrive/' + path, {
    method, signal: AbortSignal.any([signal, AbortSignal.timeout(100000)]), cache: 'no-store',
    headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  const data = await response.json().catch(() => null)
  if (!response.ok || !data) throw new Error(response.status === 401 ? '管理员登录已过期，请重新登录' : data?.error || `TgtoDrive 请求失败（HTTP ${response.status}）`)
  return data
}

// 单个服务读取失败不影响另一个已配置的来源。
export async function configuredRE0Providers(token: string, signal: AbortSignal): Promise<RE0Provider[]> {
  const [nan, drive] = await Promise.allSettled([
    nanShareRequest<NanShareConfigView>(token, 'config', signal),
    tgtoDriveRequest<TgtoDriveConfigView>(token, signal, 'config'),
  ])
  const providers: RE0Provider[] = []
  if (nan.status === 'fulfilled' && nan.value.configured) providers.push('NanShare')
  if (drive.status === 'fulfilled' && drive.value.configured) providers.push('TgtoDrive')
  if (!providers.length && (nan.status === 'rejected' || drive.status === 'rejected')) throw new Error('RE0 来源配置读取失败')
  return providers
}
