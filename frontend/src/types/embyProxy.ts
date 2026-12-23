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

export async function primaryProxy(token: string, signal: AbortSignal, draft?: EmbyProxyConfig & { allowDownload?: boolean }): Promise<EmbyProxyStatus> {
  const result = await embyRequest(token, 'proxy', signal, draft)
  if (!result.config) throw new Error('未返回主 Emby 反代配置，请重新读取。')
  if (!Number.isInteger(result.config.port) || result.config.port < 1024 || result.config.port > 65535) {
    throw new Error('未返回有效的主 Emby 监听端口，请重新读取。')
  }
  return { ...result, config: { ...defaults, ...result.config }, allowDownload: !!result.allowDownload }
}
