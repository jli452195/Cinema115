import { embyRequest } from './emby'

export interface EmbyProxyConfig {
  enabled: boolean
  debug: boolean
  directLinkCacheMinutes: number
  port: number
  url: string
  accountId: string
}

export interface EmbyProxyStatus {
  config: EmbyProxyConfig
  allowDownload: boolean
  listening: boolean
  error: string
}

const defaults: Omit<EmbyProxyConfig, 'port'> = {
  enabled: false, debug: false, directLinkCacheMinutes: 9, url: '', accountId: '',
}

export type EmbyProxyDraft = Omit<EmbyProxyConfig, 'debug'>

// 反代配置和即时调试开关独立提交，防止旧草稿覆盖全局状态。
export function primaryProxy(token: string, signal: AbortSignal, draft?: EmbyProxyDraft & { allowDownload?: boolean }) {
  return requestStatus(token, signal, 'proxy', draft)
}
export function setProxyDebug(token: string, signal: AbortSignal, debug: boolean) {
  return requestStatus(token, signal, 'proxy/debug', { debug })
}
async function requestStatus(token: string, signal: AbortSignal, path: string, body?: object): Promise<EmbyProxyStatus> {
  const result = await embyRequest(token, path, signal, body)
  if (!result.config) throw new Error('未返回主 Emby 反代配置，请重新读取。')
  if (!Number.isInteger(result.config.port) || result.config.port < 1024 || result.config.port > 65535) {
    throw new Error('未返回有效的主 Emby 监听端口，请重新读取。')
  }
  return { ...result, config: { ...defaults, ...result.config }, allowDownload: !!result.allowDownload }
}
