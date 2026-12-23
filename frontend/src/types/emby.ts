import { catalogAPI } from '../composables/usePortalAuth'
import type { MediaLibraryItem } from '../utils/mediaLibraries'
export interface EmbyItem { id: string; type: string; name: string; libraryId: string; season: number; episode: number; endEpisode: number }
export interface EmbyMatch { kind: 'tv' | 'movie'; tmdbId: string; state: 'present' | 'absent' | 'unknown' | 'stale'; items: EmbyItem[]; episodeCount: number }
export interface EmbyMissingSeason { season: number; lastEpisode: number; ownedCount: number; missingCount: number; ranges: { first: number; last: number }[] }
export interface EmbyMissingSeries { key: string; tmdbId: string; title: string; posterUrl: string; missingCount: number; seasons: EmbyMissingSeason[] }
export interface EmbyMissingNotice { code: string; level: 'info' | 'warning'; message: string; count?: number }
export interface EmbyMissingPage { items: EmbyMissingSeries[]; ready: boolean; configured: boolean; syncedAt: string; notices: EmbyMissingNotice[]; checkedSeries: number; excludedCount: number; summary: { series: number; seasons: number; episodes: number }; total: number; offset: number; nextOffset: number; hasMore: boolean }
export interface EmbyMissingSource { seriesId: string; tmdbId: string; title: string; libraryId: string; episodeCount: number }
export interface EmbyMissingPreview { scope: string; key: string; revision: string; title: string; missingCount: number; sources: EmbyMissingSource[] }
export interface EmbyMissingExclusion extends EmbyMissingSource { id: string; excludedAt: string }
export interface EmbyMissingExcludedPage { service: string; items: EmbyMissingExclusion[]; count: number; total: number; offset: number; nextOffset: number; hasMore: boolean }
export interface EmbySyncSettings { enabled: boolean; intervalDays: number; time: string }
interface EmbyConnectionInput { url: string; apiKey: string }
interface EmbyTestResult { libraries: MediaLibraryItem[]; server: { Id: string; ServerName: string; Version: string } }
export class EmbyConnectionSavedError extends Error {
  readonly connectionSaved = true
  constructor(message: string, readonly config: EmbyConfig) { super(message); this.name = 'EmbyConnectionSavedError' }
}
export function testEmbyConnection(token: string, signal: AbortSignal, input: EmbyConnectionInput): Promise<EmbyTestResult> {
  return embyRequest(token, 'test', signal, input)
}
export async function primaryConnection(token: string, signal: AbortSignal, input?: EmbyConnectionInput): Promise<EmbyConfig> {
  const config: EmbyConfig = await embyRequest(token, input ? 'connection' : 'config', signal, input)
  if (typeof config.configured !== 'boolean' || (input && !config.configured) || (config.configured && !config.url?.trim())) {
    throw new Error('未返回有效的主 Emby 连接配置，请重新读取。')
  }
  return config
}
export interface EmbyConfig { url: string; configured: boolean; libraryIds: string[]; serverId: string; serverName: string; webhookPath: string; webhookBaseUrl: string; refreshAfterOrganize: boolean; refreshPathMappings: string; deepDeleteEnabled: boolean; syncSettings: EmbySyncSettings }
export interface EmbyStatus { status: string; configured: boolean; count: number; scanned: number; syncedAt: string; lastError: string; webhookAt: string; webhookEvent: string; webhookError: string; pending: number; failed: number; connected: boolean; connectionError: string; eventError: string; metadataPending: number; metadataFailed: number; updatesReady: boolean; updatesError: string; updatesStatus: 'waiting' | 'building' | 'ready' | 'failed'; nextSyncAt: string; syncRetryCount: number; syncRetryAt: string }
export async function embyRequest(token: string, path: string, signal: AbortSignal, body?: object, method: 'GET' | 'POST' | 'PATCH' | 'DELETE' = body === undefined ? 'GET' : 'POST') {
  const response = await fetch(path === 'library-check' || path.startsWith('media/') ? catalogAPI(`emby/${path}`) : `/api/admin/emby/${path}`, { method, signal: AbortSignal.any([signal, AbortSignal.timeout(90000)]), headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: body === undefined ? undefined : JSON.stringify(body) })
  if (method === 'DELETE' && response.status === 204) return {}
  const data = await response.json().catch(() => null)
  // 仅保存连接的特定响应表示凭据已落盘，普通校验失败仍保留原草稿。
  if (path === 'connection' && method === 'POST' && response.status === 400 && data?.connectionSaved === true
    && data.config?.configured === true && typeof data.config.url === 'string' && data.config.url.trim()) {
    throw new EmbyConnectionSavedError(data.error || '成员地址同步失败', data.config)
  }
  if (!response.ok || !data) throw new Error(response.status === 401 ? '登录已过期，请重新登录' : data?.error || `Emby 请求失败（HTTP ${response.status}）`)
  return data
}
