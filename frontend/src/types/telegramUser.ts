export interface TelegramUserStatus {
  apiId: number
  configured: boolean
  botConfigured: boolean
  hasSession: boolean
  authorized: boolean
  name: string
  username: string
  avatarId?: string
  stage: 'idle' | 'code' | 'password'
  bot: string
  maskedPhone?: string
  codeLength?: number
  codeDelivery?: 'app' | 'sms' | 'call' | 'email' | 'other'
  resendAfterSec?: number
  passwordHint?: string
}
export interface TelegramQRLoginStatus {
  qrId: string
  status: 'pending' | 'authorized' | 'password' | 'failed' | 'cancelled'
  url?: string
  expiresAt?: number
  error?: string
  account: TelegramUserStatus
}
export interface TelegramChannel { id: string; title: string; username?: string; avatarId?: string }
export interface TelegramChannelConfig { account: TelegramUserStatus; channels: TelegramChannel[] }
export interface TelegramChannelPage { channels: TelegramChannel[]; selectionToken: string; nextCursor: string; config?: TelegramChannelConfig }
export interface TelegramChannelMetadata {
  episode?: string; specs?: string[]; size?: string
  season?: number; episodeNumber?: number
  resolution?: string; dynamicRange?: string; source?: string; platform?: string
  videoCodec?: string; bitDepth?: string; frameRate?: string; audio?: string; subtitles?: string; releaseGroup?: string
}
export interface TelegramChannelLink { type: '115' | 'ed2k'; url: string; metadata?: TelegramChannelMetadata; file?: { name: string; hash: string; sizeBytes: string } }
export interface TelegramChannelSource { id: string; type: 'telegraph'; url: string; label: string }
export interface TelegramChannelResource { id: string; title: string; text: string; channel: TelegramChannel; sourceUrl: string; postedAt: string; links: TelegramChannelLink[]; metadata?: TelegramChannelMetadata; version?: string; sources?: TelegramChannelSource[]; verified?: boolean }
export interface TelegramChannelSourceGroup { id: string; title: string; links: TelegramChannelLink[] }
export interface TelegramChannelSourceResult { sourceId: string; pageTitle: string; groups: TelegramChannelSourceGroup[]; shareGroups?: TelegramChannelSourceGroup[]; cached: boolean; expiresAt?: string }
export interface TelegramChannelSearchResult { baseCount?: number; items: TelegramChannelResource[]; warnings: { channel: TelegramChannel; error: string }[]; cursor: string; hasMore: boolean; partial: boolean; cached: boolean; expiresAt: string; retryAt?: string; truncated?: boolean }
interface ChannelProgress { stage: 'more' | 'id' }
export interface BotVersionLink { id: string; label: string; url?: string }
export interface BotResourceVersion {
  id: string; groupTitle: string; title: string; tmdbId?: string
  quality?: string; spec?: string; size?: string; metadata?: TelegramChannelMetadata
  links: BotVersionLink[]
}
export interface BotCallbackAction {
  id: string; label: string; kind: 'ed2k_export' | 'ed2k_item'; count?: number; expired?: boolean
}
export interface BotED2KFile {
  id: string; url: string; name: string; hash: string; sizeBytes: string
  title?: string; tmdbId?: string; metadata?: TelegramChannelMetadata
}
export interface BotSearchResult {
  text: string
  items: { id: string; title: string; tmdbId?: string; size?: string; kind: 'resource' | 'page' }[]
  links: string[]
  remaining?: number; page?: number; empty: boolean; allLoaded?: boolean
  cached: boolean; expiresAt?: string; partial?: boolean; warning?: string
  versions?: BotResourceVersion[]
  ed2kExport?: BotCallbackAction
  ed2kActions?: BotCallbackAction[]
  ed2kFiles?: BotED2KFile[]
}
export interface BotResolveResult {
  id: string; kind: BotCallbackAction['kind']; message: string
  files: BotED2KFile[]; ed2kFiles: BotED2KFile[]
  partial: boolean; warning: string; cached: boolean
}
export interface BotSearchStreamEvent { complete: boolean; result: BotSearchResult }
export interface BotSearchProgress { stage: 'queued' | 'waiting' | 'collecting'; position?: number }
export class TelegramSearchError extends Error {
  constructor(message: string, public code = '', public retryAt?: string) { super(message) }
}
const responseError = (data: { error?: string; code?: string; retryAt?: string } | null, fallback: string) => new TelegramSearchError(data?.error || fallback, data?.code, data?.retryAt)
export async function telegramUserRequest<T>(token: string, path: string, signal: AbortSignal, body?: object): Promise<T> {
  const timeout = path === 'search' || path === 'select' || path === 'resolve' ? 140000 : 75000
  const response = await fetch(`/api/admin/telegram-user/${path}`, { method: body === undefined ? 'GET' : 'POST', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, signal: AbortSignal.any([signal, AbortSignal.timeout(timeout)]), body: body === undefined ? undefined : JSON.stringify(body) })
  const data = await response.json().catch(() => null)
  if (!response.ok || !data) throw responseError(response.status === 401 ? null : data, response.status === 401 ? '管理员登录已过期，请重新登录' : 'Telegram 请求失败，请稍后重试')
  return data
}

export async function telegramUserSearchStream(token: string, signal: AbortSignal, body: object, onResult: (event: BotSearchStreamEvent) => void, onProgress?: (progress: BotSearchProgress) => void): Promise<void> {
  const requestSignal = AbortSignal.any([signal, AbortSignal.timeout(140000)])
  const response = await fetch('/api/admin/telegram-user/search-stream', { method: 'POST', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json', Accept: 'text/event-stream' }, signal: requestSignal, body: JSON.stringify(body) })
  return readTelegramStream(response, onResult, onProgress, '页面连接已中断；已开始的搜索仍在后台收尾，可重新打开查看')
}

export async function telegramChannelSearch(token: string, signal: AbortSignal, body: object, onProgress: (progress: ChannelProgress) => void): Promise<TelegramChannelSearchResult> {
  const response = await fetch('/api/admin/telegram-user/channels/search', {
    method: 'POST', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json', Accept: 'text/event-stream' },
    signal: AbortSignal.any([signal, AbortSignal.timeout(75000)]), body: JSON.stringify(body),
  })
  if (response.ok && !response.headers.get('Content-Type')?.startsWith('text/event-stream')) return response.json()
  const interrupted = '频道搜索已中断，请重试'
  let result: TelegramChannelSearchResult | undefined
  await readTelegramStream(response, (event: { complete: boolean; result: TelegramChannelSearchResult }) => {
    if (event.complete) result = event.result
  }, onProgress, interrupted)
  if (!result) throw new TelegramSearchError(interrupted, 'stream_interrupted')
  return result
}

async function readTelegramStream<T extends { complete: boolean }, P>(response: Response, onResult: (event: T) => void, onProgress: ((progress: P) => void) | undefined, interrupted: string) {
  if (!response.ok || !response.body) {
    const data = await response.json().catch(() => null)
    throw responseError(response.status === 401 ? null : data, response.status === 401 ? '管理员登录已过期，请重新登录' : 'Telegram 搜索请求失败')
  }
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let complete = false
  const consume = (block: string) => {
    let event = ''
    const data: string[] = []
    for (const line of block.split(/\r?\n/)) {
      if (line.startsWith('event:')) event = line.slice(6).trim()
      else if (line.startsWith('data:')) data.push(line.slice(5).trimStart())
    }
    if (!data.length) return
    const value = JSON.parse(data.join('\n'))
    if (event === 'error') throw responseError(value, 'Telegram 搜索请求失败')
    if (event === 'status') onProgress?.(value as P)
    if (event === 'result') {
      const update = value as T
      complete ||= update.complete
      onResult(update)
    }
  }
  try {
    while (!complete) {
      const { done, value } = await reader.read()
      buffer += decoder.decode(value, { stream: !done })
      buffer = buffer.replace(/\r\n/g, '\n')
      let boundary = buffer.indexOf('\n\n')
      while (boundary >= 0 && !complete) {
        consume(buffer.slice(0, boundary))
        buffer = buffer.slice(boundary + 2)
        boundary = buffer.indexOf('\n\n')
      }
      if (done) break
    }
    if (!complete && buffer.trim()) consume(buffer)
    if (!complete) throw new TelegramSearchError(interrupted, 'stream_interrupted')
  } finally {
    await reader.cancel().catch(() => {})
    reader.releaseLock()
  }
}
